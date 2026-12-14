# Support matrix

Hardware-supported package paths: 0.

The opt-in DE25 Dreamcast loader has host tests for fault detection without
input, reselection of the status cursor, sticky-fault STOP, blocked unsafe
restart, MENU recovery and cold relaunch. The register model exercises
the real disc worker. Host tests cover local FBR1 screenshots, interrupted
copies, descriptor seals and displayed MENU slot checks. The guest reader
requires a package advertising FBR1. The idle MENU reader uses the existing
DE25 DMA grant. Both are diagnostics. Live memory fault recovery and
guest capture need exact-bundle DE25 qualification. Physical video and
audio acceptance still require HDMI.

Dreamcast GD-ROM host tests cover ATA NOP during PIO and DMA reads,
including discarding a staged word in the Verilated mailbox and reading
the next sector request from its first byte. These tests give no new
hardware support status.

The opt-in DE25 Dreamcast path has host and RTL simulation coverage for Q
subcode, CD-DA playback, pause, resume, repeats and range changes. The
native mixer simulations cover stereo routing and both DSP external
inputs. Hardware playback and package qualification remain open.

DE10 native PC capture is opt-in for the single sealed package identified in
[Native PC capture](../ARCHITECTURE.md#native-pc-capture). Host tests exercise
managed start, graceful stop, failure, abort and worker retirement on a core
change or fault. The managed command path awaits exact-bundle kit qualification.

The persistent GP shell has host coverage for button delivery from a full
controller snapshot, neutral input on detach and late callbacks after detach.
The Dreamcast controller word has a separate stick and button encoding test.
These checks do not qualify either path on hardware.

Selected-MENU startup and its DE10 splash fallback have host unit coverage.
When MENU fails and splash loads successfully, the runtime remains idle without
a MENU display. DE25 rejects the Cyclone V splash before programming. Failure
of both routes remains reboot-required; this is not failed-transfer recovery
qualification. The changed fallback still needs exact-bundle DE10 kit acceptance.

The [2026-11-08 ordinary DE25 development record](../../../docs/validation/2026-11-08-de25-ordinary-dev-kit/README.md)
adds exact-artifact native evidence for standard ZX81 on default-off bundle
`61a4b0aa`: BASIC load/run/reload, Stop/relaunch, idle and active OS reboot,
physical USB P input and one physical F12/Escape allocated-chooser cycle on the
earlier e649 firmware tuple. A subsequent firmware-only update to pinned stock
Terasic FIT `bb6a48c7` passes native boot, ordinary BASIC7/9/7, idle/active OS
reboot and fresh launch/Stop without physical intervention. It changes no
kernel/root/software. One idle and one active ordinary runtime SIGKILL also
recover the full selected group and fresh MENU in the same stock-firmware boot;
fresh BASIC7/9 and Stop pass after each. These bounded cases do not qualify
arbitrary failed uploads, dirty SAVE, guest resumption or display stress, and
no diagnostic firmware is relabelled as normal. The stock tuple also passes
normal ROM SAVE capture/persist/ack through Stop, exact 923-byte catalog hash,
one owned host restart and fresh saved-program LOAD9/edit7/reload9; normal
media CAS restores the original entry and Stop returns idle/free. A later
software rollback/restore trial accepts both API transitions and restores the
same normal bundle at generation3, but its factory-bundle BASIC control fails
with0/0 and no7. The original failure remains retained. A later observed-empty-ROM-prompt
fixture passes one factory generation4 and one restored normal generation5
LOAD/RUN7/Stop control with exact accepted transitions and retained data. This
adds bounded functional rollback/restore evidence without establishing the
original failure's cause or arbitrary failed-upload recovery. Partial-persona loading remains unsupported under #1568, explicitly
waived only as an ordinary development-milestone blocker.

| Capability | Software coverage | Hardware acceptance |
| --- | --- | --- |
| DE25 volatile development `core-load` of the sealed MENU package; library launch still rejects MENU and DE10 remains idle-configuration-only | native lifecycle regression covers DE25 admission through the package driver and preserves the DE10 policy | exact J8G MENU package smoke and restore evidence is required for the current deployed bundle; prior unsupported admission was caused by the runtime's idle-configuration-only gate |
| DE25 standalone `fes.menu` 60 Hz early back-slot handoff (`COMPLETE_FRAME_ACK=0`) and 200 us `PresentMenuSlot` polling | `scanout/sim.py --case all` (`early-ack`), Qsys `interconnect_sim.py` pass on sealed Quartus Pro 26.3 project (`be2297c6`, min setup slack `0.673 ns`, min hold `0.000 ns`), `test_de25nano_scanout.py` + `test_build_de25_menu_package.py` (69 tests), and `libmister-runtime` native/truth tests | `de25-cbl` (`TRWU8CBL`) diagnostic (`configure_menu` loading sealed `.fcore` `a2cb9fac` on baseline dual-boot bundle `ae503740`): baseline 30 Hz `30.0937 fps` (`scanout_wait_avg_ms=25.5014 ms`) vs early-ack 60 Hz `60.1023 fps` across 180 frames (`frame_interval_avg_ms=16.6383 ms`, `present_avg_ms=12.2376 ms`, `scanout_wait_avg_ms=10.9013 ms`, 0 underflows, `de25_restore` PASS); managed Kit D25 (`de25-j8g`) exact-artifact acceptance of both the sealed MENU package and the updated 200 us runtime bundle (`0d1de35d`) remains pending |
| Recovered idle MENU presentation error lifetime | runtime regression covers failed request, fresh display generation, error retained until confirmed redraw, preserved unrelated lifecycle failure, and failed-cleanup behavior | reporting repair not deployed or hardware-qualified; 2026-11-11 source536 switcher trial recovered pictures but retained a global HDMI-readiness error; #1642 stays open |
| DE25 scanout1.3 config-only hotplug/deadline cancellation | Actual RTL presentation/clock/epoch/STOP/slot cases, typed deadline and clean cached retirement receipt refusal matrix, native Runtime no-program/no-CPU-reset tests, actual AArch64 kernel KUnit | none for1.3; new matching artifacts and physical switcher/audio/video qualification remain required |
| DE25 configfs submission deadline and worker lifetime | Real-clock blocked-write/close fixtures check bounded caller failure, sticky uncertainty, refused replay and a real competing flock after manager destruction; successful, short, close-error and far-future submissions cover the same worker | [ordinary native control](../../../docs/validation/2026-11-08-de25-ordinary-dev-kit/submission-deadline.md) passes at runtimea495366c / producer644ed8017: supported activation, BASIC7/9/7 and Stop/MENU, then original61a4 restoration/control; blocked callback behavior remains software evidence, without kernel-call cancellation or SoC-wide failed-upload containment |
| Format5 DE25 full-base/default-persona package parsing and optional format2 selected-persona admission, retained-file recheck and cross-reader identity | shared structural corpus, default/16K Python/Go receipt vectors, composed-load protocol and serialized Stop/fresh-load lifecycle tests; static dispatch stays default-off; explicit qualification builds additionally require the cold-start programmer contract | none; qualified static producer and physical qualification remain required |
| Static DE25 startup overlay formats: deferred-owner base and separate initial partial persona | parsed complete FDT shapes; existing full-load modes retain their bytes; no programming-profile selection or cold-load lifecycle admission | none; kernel and runtime integration and exact-artifact physical startup remain required |
| DE25 two-tier persistent HDMI+PR shell (`de25-hdmi-pr-shell-v1`, `ProgramTwoTierSlot`, `TwoTierStatus`, `FES_DE25_DMA_OWNER_WINDOW_REAP` window-only retire without older-kernel fallback, and full-FPGA Tier-2 teardown fallback) | `de25_fpga_manager_test`, `de25_pr_control_test` (`allow_core_personas`), `de25_hps_window_test` (`OWNER_WINDOW_REAP` required + poisoning), `test_de25_kernel_platform.py`, `test_de25_owner_image.py`, and kernel KUnit persistent-shell/veto/mid-apply cases; production `NativeHardware` package/daemon admission remains closed pending qualification | `de25-cbl` (`TRWU8CBL`) Stage B2 Phase 1B diagnostic proof (`9ab291cc2`, Quartus Pro 26.3 `pr_base_b2`/`persona_idle_b2`/`persona_zx81_b2`/`persona_486sx_b2` timing closed): continuous 720p60 scanout across `idle` -> `zx81` -> `486sx` (256 MiB SMMU DDR window, live Bochs BIOS+VGA POST, leased-window PR veto, `OWNER_WINDOW_REAP`, `fault=0x00000000`) -> `idle` (0 underflows/errors) and 21/21 byte-exact baseline restore; production daemon/package admission and managed Kit D25 (`de25-j8g`) exact-artifact acceptance remain pending |
| DE25 persistent HDMI+PR shell daemon session (`Runtime::HdmiPrShell`, `ProductionHardware` persistent shell adapter, `QuiesceIdleForPersistentShell`, protocol-2 `hdmi_pr_shell_{status,start,switch,stop_to_idle,shutdown}`, `mister-runtime hdmi-pr-shell-*`, automatic Tier-1 -> Tier-2 teardown, and idle MENU restore; active-persona `FesGpCoreDriver` binding, Protocol 2 `active_package`/`media_units`/`de25-hdmi-pr-shell-v1` reconciliation, `ZeroPc386GuestMemory`, keyboard/mouse/controller/tape/RO-floppy runtime I/O) | `protocol_test` (`TestHdmiPrShellProtocolParsingAndEncoding`), `runtime_test` (start/switch/stop-to-idle/shutdown, idle-health suppression, active-persona `active_package` + volatile `core_data` + Protocol 2 input, Tier-1 -> Tier-2 `LoadCore` handoff, MENU restore, poisoned -> `reboot_required` + `RecoverIdle`), `daemon_server_test` (`TestHdmiPrShellSocketLifecycleAndTier2Handoff`), FogCast `TestHdmiPrShellActivePersonaValidationAndReconcile`, and refreshed `de25-combined-proof.json` (14 cases, `build_test.py` 22 tests OK); `archive-audit` clean | `de25-cbl` (`TRWU8CBL`, 2026-12-11, head `b28a77ba7`): exact-head `fogcast-api` -> `mister-agent` -> `mister-runtime` -> sealed bundle `b8945449` (`control_build_id=fbd02415`) on staged `out/de25-kernel-pr132-exact` kernel (`boot_id=cf59e90b`): `GET /api/v1/session/hdmi-pr-shell` read-only with lease `free`, `POST start` (`idle`, lease `held`), `switch zx81` (`caps=0x680f`, HDMI `[K]`), `stop_to_idle`, `switch 486sx` (`caps=0x3109`, 256 MiB HPS window, HDMI Bochs VGABios/BIOS), `stop_to_idle` (`hot_swap_count=4`), `shutdown` -> `idle`, plus `start` -> `switch zx81` -> `POST /api/v1/session/stop` teardown -> `idle`, stock `LINUX.ITB`/`Image`/`DTB` byte-exact restore, and `21/21` `scripts/de25_restore.py` PASS; `de25-cbl` (2026-12-12, head `e233f98c4`) Milestone #3 end-to-end signed `.fhshell` HIL (`pkg=aa8596db`, `key=2350fadd8e251780`): direct `mister-runtime` untrusted-path refusal (`invalid_package`), unsigned & wrong-key `.fhshell` upload `400` fail-closed, untrusted-path `start` `400` fail-closed, signed `.fhshell` `201` install / `200` idempotent / `select` / `409 HDMI_PR_SHELL_SELECTED` delete guard, empty-args `start` -> 5-persona `8`-hot-swap cycle (`zx81`, `486sx`+HPS window, `pong`, `riscv`, 6 MS2109 HDMI captures) -> `shutdown` -> `idle`, byte-exact restore, and `21/21` `scripts/de25_restore.py` PASS; `de25-cbl` (2026-12-12, code head `ed2818e85`) interactive PR-shell driver HIL: `GET /api/v1/session` active-state reconciliation + MS2109 PNGs across all 5 personas (`hot_swap_count=5`, `fes.video.session-display` withheld) — `zx81` (`fes.zx81`, `set_keyboard_hid` typing `NEW BL`, `set_controller`, unit-0 tape `insert_media`/`eject_media`), `486sx` (`fes.pc386`, 256 MiB HPS window, paged ATA unit-0 `1 MiB..2048 MiB`, `fes.fabric.de25-ata-paged` + `fes.fabric.de25-hps-window`, `set_keyboard_hid`, `send_mouse_relative`, Bochs VGABios/BIOS POST), `pong` (`fes.pong`, `fes.simple-game` `1.0`), `riscv` (`fes.riscv`, `fes.application` `1.0`), `stop_to_idle`, `shutdown`, byte-exact restore, and `21/21` `scripts/de25_restore.py` PASS; managed Kit D25 (`de25-j8g`) exact-artifact package admission remains pending |
| DE25 persistent HDMI+PR shell bundle reader and session lifecycle (`OpenDe25HdmiPrShellBundle`, trusted-root `O_NOFOLLOW` confinement, `package_id` binding, Ed25519 `signature.json` binding, `.fhshell` packaging/signing, `De25PrBridgeMmio`, `FesGpTransport::de25_pr_bridge`, `De25HdmiPrShellSession`, `de25-hdmi-pr-shell` CLI) | `de25_hdmi_pr_shell_test` covers bundle tamper/`sta_rows`/slack/POF0/symlink/writable/>64 KiB `build-inputs.json` derived-identity verification (`record`/`design`/`build_id`/`control_build_id`/`package_id`), trusted-root refusal (`ErrorCode::invalid_package`), `package_id` mismatch/resolution, `signature.json` validation, 3-persona and 5-persona (`idle`/`zx81`/`486sx`/`pong`/`riscv`) manifest parsing and `FindPersona` lookup, `FreezeTwoTierSlot`, `before_resume` while frozen, `De25PrBridgeMmio` allowlist, stale-GPO hot-swap GP toggle, full `Start` -> `zx81` -> `idle` -> `486sx` (HPS DDR window) -> `idle` -> `Shutdown` lifecycle, and partial `Start` failure `Revoke()` cleanup; `de25-hdmi-pr-shell --run-cycle` dynamically iterates all bundled non-idle personas, and `.fhshell` signing/packing + `pong`/`riscv` dual-clock GP+720p RTL is covered in `test_de25_hdmi_pr_shell_producer.py` (8/8 OK) | `de25-cbl` (`TRWU8CBL`, 2026-12-11) diagnostic `de25-hdmi-pr-shell --run-cycle`: earlier 3-persona bundle `b8945449` (`control_build_id=fbd02415`) on staged `out/de25-kernel-pr132-exact` kernel passed `Start` 720p60 bars -> `zx81` `[K]` (`caps=0x680f`) -> `StopToIdle` -> `486sx` Bochs VGABios/BIOS (`caps=0x3109`, 256 MiB HPS DDR window) -> `StopToIdle` (`hot_swaps=4`, `underflows=0`, `faulted=0`) -> `Shutdown` + 4 HDMI captures and 21/21 byte-exact baseline restore; subsequent 5-persona bundle `45f7c1b2` (`build_id=45f7c1b24f6a549a30c3e8213bf1e9a2`, `control_build_id=48734d4a93acb75ef22f5c5cd0688e07`, `package_id=aa8596db9a84341633b856f00e5119dc9ec93016f908e90304db4bb50a599ed5`, runtime `1d9134ab1`) on staged `out/de25-kernel-pr132-exact` (`6.12.11-fes-de25-owner`, `kernel_notes_sha256=07bd5c6d`) + `out/de25-pr-bl31-bundle/u-boot.itb` (`14e909c7`) passes `idle` -> `zx81` (`caps=0x680f`) -> `idle` -> `486sx` (`caps=0x3109`, 256 MiB HPS DDR window) -> `idle` -> `pong` (`caps=0xf`) -> `idle` -> `riscv` (`caps=0x3`) -> `idle` (`hot_swaps=8`, `underflows=0`, `faulted=0`) -> `Shutdown` + 6 HDMI PNG captures (`m4-{idle,zx81,486sx,pong,riscv,idle_return}.png`) and 21/21 byte-exact `scripts/de25_restore.py` restore; 2026-12-12 Milestone #3 HIL (`e233f98c4`) verifies direct C++ `mister-runtime` trusted-root confinement, Ed25519 `.fhshell` store install/select/delete guards, and 5-persona `8`-hot-swap cycle via `fogcast-api` + `mister-agent` with `21/21` byte-exact restore; managed Kit D25 (`de25-j8g`) exact-artifact package admission remains pending |
| Internal DE25 cold base/persona loading in the existing programmer: pinned payloads, fresh cold identity, freeze/load/verified resume, child-before-parent release and sticky uncertainty | modeled configfs plus the actual PR protocol consumer; replacement, source/staging races, late/partial operations, identity/ownership refusal and retained-image tests; production selection remains closed | none; protected register binding, matching kernel/package admission and exact-artifact board startup remain required |
| DE25 cold-start register address/permission adapter and matched-kernel static contract | exact CPU-address/page mapping, refused-offset/no-open checks, real protocol client through translated modeled CSRs; missing/malformed/duplicate contracts refuse before programming | none; opens no resource or mapping at construction and supplies no physical clock/bridge lifetime qualification |
| Owned DE25 cold-start CSR mapping lifetime | native software fixtures cover fresh A/B/A base mappings, per-access lease/deadline/exact-overlay checks, explicit close, no replay after map/control/unmap/close faults and no Resume after changed base/persona overlays; borrowed transport injection is test-only | none; normal builds leave static dispatch off; physical clock/bridge and exact-artifact startup qualification remain required |
| Board-independent MENU presentation/memory contracts and sticky failed-revoke gate before idle or replacement programming | focused grant and lifecycle fault-injection tests; DE25 adapter/factory require the matched ABI3 owner kernel | pending exact-artifact acceptance; no new hardware support |
| Explicit per-frame MENU mapping agreement; unaware peers refused before fd sharing, UI unmaps before commit/failure reply and remaps same-generation storage | protocol/runtime and real local mmap/socket tests; persistent DE10 contract retained | pending exact-artifact acceptance; DE25 presenter/factory physical acceptance pending |
| Internal DE25 MENU DMA adapter: build-bound allocation, observed black bootstrap/completion, coherent slot publication and kernel drain/reference retirement; failed polls retain same-generation cached health counters in the original error; inherited revoked grants wait for the same kernel's serialized drain before peer retirement | injected kernel-operation tests cover transitional exposed/pending flags, EAGAIN, deadlines and sticky errors; target compilation and changed-artifact native acceptance remain required | no new physical acceptance; kernel/ioctl whole-operation bounds remain a separate gate |
| Internal DE25 allocated session display using existing GP visibility control and kernel-only frame publication; fresh storage on reopen with monotonic logical completion and per-frame mapping | kernel model includes retirement CLEAR; allocation/control tests cover confirmed completion before retirement, odd-frame close/reopen, slot restart, late publication, pinned peers and uncertain quiescence; first-failure logging and refusal counters have focused coverage | [source-a35 native trial](../../../docs/validation/2026-11-04-de25-standard-zx81/README.md#reset-export-package-and-native-trial) passes UI/SAVE/reload/crash/reboot; fresh postboot picker fails. Reporting deployed at source510; the failure did not recur and its cause remains open; no full acceptance |
| DE25 standard computer profile through the shared FesGp driver, allocated overlay/session binding and protocol2 agent | admission by declared interfaces (shell, machine interfaces with their dependencies, one medium per unit, persistence words with one machine layout; any core id), bridge readiness, programmer overlay, allocation and shared lifecycle tests; retains the separate BRAM profile without fallback | canonical standard package and exact-artifact native acceptance pending |
| DE25 MiSTer shell profile (`de25-mister-shell-v1`): `fes.mister-shell` 1.0 admission by its declared interfaces, `De25MisterShellCoreDriver` (shell/core-magic/configuration-string Identify, reset-held Quiesce, GPO/GPI exchange), allocated scanout overlay and session display bound through the shell's DISPLAY/REPLY channel | register-model driver tests (Identify with the configuration string and reset held, another image refused before any write, an image offering less than the package's declared minor refused, missing core magic timing out, the configuration string's first zero), display-channel single-command and poisoning tests, session display binding, strict Go agent acceptance of the profile | 2026-12-13, Kit D25 CBL, exact-head runner: Template_MiSTer (`mister.template` 0.0.0-g5451a2962112) lifecycle smoke 8/8 (install, launch, active session, HDMI video, Stop to Home, idle) with restore verified; a smoke only, no port conformance, OSD, file I/O or input acceptance |
| Optional package `[source]` provenance: parsed with `corepackage.validateSource`'s rules, notice limited to 16 KiB as JSON-escaped, echoed whole in protocol-2 descriptors | valid and invalid manifest forms, the escaped-size boundary, serializer output and a response with two largest-notice descriptors (running and inspected) under 64 KiB, strict Go agent shape | carried by the Template_MiSTer smoke package above |
| Production platform guard: exact DE10 ARMv7 or DE25 AArch64 device-tree identity; DE25 additionally requires existing exclusive lease, matched kernel receipt, owner0600 and ABI3 | covered by native identity/ordering and unavailable-adapter tests | exact-artifact DE10 guard acceptance pending; DE25 factory/MENU exact-artifact acceptance pending |
| DE25 computer CPU MMIO translation shared by production and maintenance: base `0x20010300`, seven read registers, one atomic GPO write and common protocol-2 error phases | resource mapping and pre-access refusal tests; client identity/rejection errors remain readable by the strict agent | [managed native diagnostic](../../../docs/validation/2026-11-04-de25-normal-zx81/README.md): repaired catalog Play/Stop, HID BASIC7/9/7 and cassette reload pass at source916; full normal-kit acceptance remains open |
| DE25 selected-driver tape-unit capabilities | native lifecycle checks report limits and current ready/empty state after each load; idle reports no units; agent validates native active profile/build identity | managed source916 reports the selected tape unit and its shared 16,375-byte BRAM limit; normal cassette selection, live replacement/eject, LOAD/RUN and owned Stop pass |
| DE25 application/computer capabilities in protocol-2 identity order | actual production C++ serializer fixture consumed by the strict Go agent client; before-repair producer/client rejection retained | [unconfirmed C1 managed trial](../../../docs/validation/2026-11-03-de25-watchdog/README.md#managed-c1-trial-and-agent-capability-ordering) rendered Home but failed agent readiness; repaired producer subsequently passes native managed readiness and image6de confirmation in the linked managed integration record |
| Internal DE25 kernel FPGA programmer: matched running-kernel receipt, retained artifact staging on writable `/run`, exclusive temporary firmware search override with exact path and stale-fallback refusal, configfs close/completion ordering, preserved uncertainty and refusal of unverified inherited overlays | native filesystem/configfs-operation tests, including override cleanup and retention on uncertainty; [explicit DE25 package/profile proof](../../../docs/validation/2026-10-31-de25-package-profile/README.md); production factory requires matched ABI3 kernel; hardware acceptance pending | [2026-10-31 known-core programmer diagnostic](../../../docs/validation/2026-10-31-de25-runtime-programmer/README.md): two loads and BASIC7; production admission, restart adoption, whole-load failure bounds and DMA fencing remain open |
| DE25 fes.memory.hps-ddr through the kernel owner's window (window ABI 2; a window ABI 1 kernel lacks `OWNER_WINDOW_REAP`, offers no window and has window machines refused at admission): one-time ABI probe, allocation per session after identity, range maps at window offsets ended by a barrier and unmap, `WINDOW_REVOKE` then `OWNER_WINDOW_REAP` release before reprogramming, the allocated overlay's window child for window machines only, and a fault check before and after a disk save's chunk reads; a window machine lost with its daemon is refused in place, with its own error and nothing touched (its window may still run and its disk is unsaved), and needs a power cycle | kernel calls scripted after `de25_dma_window.c` (ABI/state refusals, range bounds, release ordering), parsed window-overlay FDT and dispatch, native lifecycle with window programming per session and fault-refused saves; kernel side KUnit (#2126) | Window ABI 2: `de25-j8g` (2026-12-12, PR #218 head `eda6da984`, kernel Image `4c96b601`, bundle `40733603`): MENU, 486SX and two PCP5 launches each Stop to idle on the same boot. Historical window ABI 1 evidence, before `OWNER_WINDOW_REAP`: [Slice 4g J8G 486SX validation](../../../docs/validation/2026-11-27-de25-pc386-s4g/summary.md) at main `0902997a89` (`ce472a1a` 486SX, bundle `4abfc6d2`, reserved pool on `6.12.11-fes-de25-owner`): zero `arm-smmu` faults across all three launches, verified FreeDOS boot, HID input, DOOM E1M1 video + HDMI audio, dirty ATA chunk save/relaunch persistence (`C:\S4G.TXT`), and verified baseline restore across the two visually observed runs (`s4g` Launch 1 and `s4g-pass2` relaunch; `s4g` Launch 2 captured black frames before Stop); lost-daemon power-cycle refusal, 486DX, and horizontal scanline dropouts in VGA text / E1M1 captures remain open |
| Explicit DE25 allocated-scanout overlay selection in the same programmer; permanent-owner marker only, unchanged default firmware overlay | native parsed-FDT, replacement/refusal and retained-uncertainty tests; production factory requires matched ABI3 kernel; hardware acceptance pending | [exact-artifact kernel DMA display diagnostic](../../../docs/validation/2026-11-01-de25-read-ahead/README.md): three captured patterns, full allocation unmap, ordinary software reboot and fresh reload/repeat pass; broader security/reset/timing and normal MENU integration remain open |
| DE25 Spectrum 48K, Spectrum 128K, +3, Pentagon and Atari ST on the standard computer profile: admitted by the interfaces each declares (not by core id), with the optional Spectrum snapshot interfaces (48K on every model, 128K on the paged models, +3 on the +3) kept optional by the retained-session guard, format-3 `gp-firmware-upload-v1` package, `firmware_path` ROM load, launch-time `fes.fabric.firmware-upload` 1.0 before release, per-machine lost-process guard | admission and refusal matrix for all three machines, plus renamed-id and mixed-interface admission; sealed-map check on the shared fixtures; driver upload, skip-when-ready, wrong-size, missing-interface, CRC and no-replay cases over the DE25 register transport against a port of `fes_firmware_upload.v`; Runtime launch that programs the unpatched payload, uploads, then releases once; size, SHA-256, link and map refusals before programming; ZX81 and MENU cases unchanged. `misteross/boards/de25nano/machine/driver_proof.py` links this driver and transport into the Verilated Spectrum 48K, Spectrum 128K and Atari ST standard tops: identity from the admitted descriptor, both release refusals, the upload to the RTL's own ready state, then the release; snapshot admission and the required-flag refusals for each Spectrum model | Kit D25 exact-head run of #2434 at `20d23201` (K3, after the #2481 HDMI clock fix): 48K, 128K, +3 and Pentagon install, launch and pass every check, including the PZX/TZX tape loads and every snapshot restore, and the Pentagon lists its TR-DOS disk; none of the 204 frame grabs is black. Earlier runs at `b2ee2df1` (K1 and K2) lost the Pentagon's tape checks to the kit display fault fixed in #2481 (#2453). These runs do not cover the Atari ST |
| DE25 production restart after a lost process: exact applied allocated overlay and staged RBF matched to an admitted outgoing package, live computer identity/SAVE guard, irreversible completed kernel revocation and last-peer proof, then verified release and ordinary MENU programming | actual programmer/allocation regressions cover MENU and standard ZX81, distinct incoming payload, normal agent publication names, stale/foreign/uncertain or still-exposed state, no repeated REAP, pinned references and post-drain changes; actual DE25 command tests cover retained loaded media and SAVE refusal; diagnostic contexts remain rejecting | [Current stock-tuple proof](../../../docs/validation/2026-11-08-de25-ordinary-dev-kit/README.md#stock-firmware-runtime-loss-recovery): one idle/active runtime exit each recovers the selected group, fresh MENU and BASIC7/9/Stop in the same boot. [Earlier source 7688e7301 proof](../../../docs/validation/2026-11-04-de25-standard-zx81/README.md#native-lost-process-recovery): idle/active runtime exits recover without reboot; one agent exit has a retained HTTP-recorder failure followed by independently verified recovery/fresh UI, without another crash. No lost-session resumption or uncertain/dirty-SAVE recovery claim |
| DE25 clean idle daemon shutdown: TERM/INT stops socket workers, proves MENU drain and no peer mappings, then releases only that context's verified overlay and firmware | real process-signal tests, retirement ordering and inherited/changed/uncertain configuration refusal tests; DE10 behavior unchanged | [2026-11-03 isolated production-daemon diagnostic](../../../docs/validation/2026-11-03-de25-watchdog/README.md#exact-normal-menu-package-and-clean-daemon-replacement): two fresh contexts in one boot, 180 frames, zero underflows, clean stops below36ms; later normal immutable software replacement and ordinary active-session reboot pass in the managed diagnostic; current bounded runtime-loss recovery is recorded above, with broader failure cases open |
| Internal DE25 computer CoreDriver: exact BRAM descriptor/build identity, shared lifecycle, HID and unit tape limits/state/insert/eject, fabric1.1 video-readiness-gated Start, no reset for live replace, sticky protocol faults | [native/AArch64 unit-media proof](../../../docs/validation/2026-10-31-de25-unit-media/README.md), scripted registers and selected-driver dispatch; explicit DE25 registry binding; production factory requires matched ABI3 kernel; hardware acceptance pending | [2026-11-01 shared-lifecycle diagnostic](../../../docs/validation/2026-11-01-de25-shared-lifecycle/README.md): two actual package loads and BASIC7; native factory/MENU acceptance and tape save pending |
| Explicit DE25 NativeHardware platform binding: selected-profile admission/recheck/capabilities, FPGA-owned core video readiness, common Identify/Start lifecycle and refusal of Cyclone V splash | native modeled programming/driver lifecycle plus scripted-register video consumer; factory/startup closed | [2026-11-01 shared-lifecycle diagnostic](../../../docs/validation/2026-11-01-de25-shared-lifecycle/README.md): known BRAM package twice, actual video readiness and BASIC7, software reboot; production idle/MENU and restart adoption pending |
| DE25 PR-control diagnostic: selected-base identity, freeze/drain, injected configuration and identity-probed resume | native/AArch64 protocol tests and actual-endpoint RTL co-simulation; production constructor remains closed | none; physical configuration and MMIO binding are unimplemented |
| DE25 atomic computer-register client: selected build/exact ABI 1.0/capability and tape-limit validation, one full-word submission, held-payload/fault/ACK checks, bounded polling, no replay after uncertainty, HID and CRC/chunked tape operations | scripted-register C++ tests and native/AArch64 client against actual endpoint/machine RTL | [2026-10-30 maintenance diagnostic](../../../docs/validation/2026-10-30-de25-linux-zx81/README.md) on one identified board; production construction remains closed |
| Explicit `de25-computer` maintenance CLI for an already configured image, selected boot/build and audited CPU resource | native build and early-refusal checks; existing protocol/MMIO consumers reused | source 24fc445a2 on TRWU8J8G with corrected FES rootfs source 24fc445a2: direct CPU probe, HOLD/RUN and observed BASIC LOAD/run/edit/reload/run pass; no production package or daemon admission |
| DE10 `fes.pc386` native capture through optional `fes.capture.pc386-native` 1.0 | runtime negotiation and package/generation-bound worker lifecycle covered by host tests | [earlier DE10 recording evidence](../../../docs/validation/2026-12-02-pc386-fogcast-e2e.md); exact-artifact HIL for the negotiated interface pending |
| DE25 `fes.pc386` (`486sx`/`486dx`) and `fes.pcp5` native capture through optional `fes.capture.pc386-native` 1.0 | Uses the same session-bound worker with immutable read-only views of the kernel-owned HPS window, retains compact `FVI1` (`INDEX8`) alongside `FVC1` (`BGRX8888`) via RTL `index8_reclaim` on clean mid-frame fallback plus paired Mode X/13h (`byte_seq_ok`) scanout bursts so `--strict` capture sees no token gaps (#268), and propagates model-specific PLL source clocks (`de25-486sx`, `de25-486dx`, `de25-pcp5`; fail-closed on unknown DE25 clocks), covered by host tests (`runtime_test` `TestDe25NativeCaptureClocks`, `test_pc386_native_capture_reader.py`, `test_pc386_native_capture.py`, and FogCast recording tests) | Exact-artifact managed DE25 kit acceptance for `486sx`, `486dx`, and `fes.pcp5` is separate from build and software tests (pending exact-head HIL) |
| DE25 `fes.pc386` (`486sx`/`486dx`) and `fes.pcp5` CPU HDMI capture-to-scanout (default-on on compatible DE25 `pc386`/`pcp5` `LoadCore` via `MaybeAutoStartCpuHdmi` (`beam`/`bilinear`/`none`/`stripes=8`), `cpu_hdmi_start`, `cpu_hdmi_status`, `cpu_hdmi_stop`, `frame`/`stripe`/out-of-order `beam` modes, `scanlines`/`grille`/`shadow_mask`/`crt_full` Cortex-A76 NEON assembly presets, default dual-Cortex-A76 `MIDR_EL1` `CpuHdmiBandHelper` for all CRT presets with single-core default on `none` and `--cpu N` override, continuous CPU-side premultiplied `ARGB8888` Tenfoot surround/focused overlay compositing via an 8 MiB 2-slot `memfd` + 3-buffer staging queue, compact `FVI1` `INDEX8` + `FV56` `RGB565` capture decoding via `MENU_CONTROL(1, 3)`, active-box `crop_960` packed `960x720` scanout via `MENU_CONTROL(1, 7)`, idempotent `cpu_hdmi_start` + atomic in-place reconfiguration preserving overlay state, Tenfoot mode options `Beam`/`Stripe`/`Frame` with legacy `"off"` normalizing to `"beam"` while keeping Protocol 2 `cpu_hdmi_stop` for teardown/diagnostics, and DE25 `486sx`/`486dx`/`fes.pcp5` `pc386_presenter` + `pc386_snapshot` removal replaced by a pure-black 720p60 CEA-861 timing generator + 3-slot `present_buffer` rotation while keeping DE10 and `hdmi_pr_shell` unchanged) | Host unit (`cpu_hdmi_test`, `menu_display_test`, `runtime_test`, TSan and ASan/UBSan on `cpu_hdmi_test` & `menu_display_test`), DE25 `pc386` low-latency Verilator (`11` tests including `test_standard_wrapper_explicit_cpu_hdmi_suppress_presenter`, `test_vga_scanout_compact_index8_palette_and_fallback`, `test_vga_scanout_byte_mode_paired_bursts`, `test_vga_scanout_index8_fallback_reclaims_token_and_real_drop_still_skips`, `test_menu_video_crop_960_active_box_and_switch`, and pure-black 720p60 + 3-slot `present_buffer` rotation), runtime lifecycle (`TestCpuHdmiRuntimeLifecycle` covering `LoadCore` auto-start, idempotent no-op start, in-place reconfigure with open overlay, stopped non-suppression, and `FailingBackend` fallback), Tenfoot (`cpu_hdmi_test.go` covering `Beam`/`Stripe`/`Frame` cycle, legacy `"off"` normalization to `"beam"`, failure fallback to surround offer, and single-`start` live reconfiguration), kernel-only `PollScanout`, protocol-2 encoding, ASAN/UBSAN, TSan, and `aarch64-linux-g++` static cross-build tests cover scaler/CRT bit-exactness, active-box `crop_960` (`172,800`-beat `960x720` fetch, black `alpha=0xFF` pillarboxes, packed `960`-stride `ScaleFrame`/`ScaleBandEx`/dual-band scaling, atomic `0 <-> 1` overlay transitions forcing double-buffered `Present`, `SetScanoutCrop` / `MENU_CONTROL(1, 7/3)` control, `TestActiveBoxCrop960BitExactAndWorkerTransitions`), compact `FVI1` (`800` B/row + 1 KiB widened `BGRX8888` DAC LUT at `+0x1FF800` + `TRAILER+5` format beat, `0`-LSB bit-exact expansion, paired Mode X/13h `byte_seq_ok` scanout bursts, 63-frame line-0/mid-frame `dac_write` and `b_black != sof_black` fallback with torn-frame abort and clean `index8_reclaim` token reuse) and `FV56` (`1600` B/row `RGB565`) decoding (`TestCompactCaptureFormatsIndex8AndRgb565BitExact`, `TestWorkerCompactIndex8FrameStripeAndBeam`), `MENU_CONTROL(1, 3)` control (`TestPresenterSuppressedControl`), CPU-side premultiplied `ARGB8888` overlay compositing (`TestOverlayAlphaCompositeBitExactAndDualBand`, `TestOverlayMemfdLifecycleAndDecoupledRefresh`, `TestCpuHdmiRuntimeLifecycle`), decoupled pre-capture/paused overlay refresh and black clear, `MENU_CONTROL(index=1)` presenter suppression (`SetCpuHdmiPresenterSuppressed` gated by `ui_active`), vblank `v>=720` prefetch hazards, `frame_valid` in-progress drop handling, `src/linux/cpu_hdmi_aarch64_asm.hpp` kernels, `ScaleBand`/`ScaleBandEx` stripe seams, `WritePillarboxesRow`, `TRAILER+3` watermarks, `"RAST"` beacon scheduling, dual-A76 helper sync/fence/affinity, slot racing, focus handoff, `Stop()` scanout zeroing, and stage telemetry (`src/linux/cpu_hdmi.cpp`); Milestone 1–3 (`PR #134`, `#139`, `#149`) merged | Earlier `de25-cbl` (`TRWU8CBL`) diagnostic on runtime `9812ba705` (bundle `c3d41e3e`, `.fcore` `d235614c`) passed all 12 FreeDOS/DOOM `frame`/`stripe`/`beam` and CRT runs with 0 underflows and clean restore ([design telemetry](../../../docs/design/cpu-hdmi-capture-path.md)); standalone `/tmp` Kit D25 (`de25-j8g`) diagnostic on commit `7c4b375e8` vs `728c3c5d2` passes `cpu_hdmi_test.opt` on `cpu2`/`cpu3` Cortex-A76 and cuts `bilinear crt_full` from `14.092–16.229 ms` to `3.450–3.989 ms` dual-core (`6.175–6.773 ms` cached `8stripe_ex`) with clean pre/post restore (`c56bf9cb`, no kit mutation); Milestone 1–2 (`de25-j8g`) and Milestone 3 (`PR #149` `crop_960` on `de25-cbl`) HIL passed with verified restore; PR #164 (`4cbe8bdd8`, bundle `28dea377`) passed all functional DE25 `de25-cbl` stages (`auto_beam` `2558` frames, `0` underflows, `FVI1` CRC match; idempotent `3056 -> 3180`; in-place `crt_full` + overlay `6400/6400` 0-LSB blend + `FVC1` revert with `0` underflows) while verified same-boot restore remains blocked on the `image 2f0c5a43` (`973a5b01`) `session/stop` self-reboot regression (`boot_id` `057d9ff2 -> c22c461b`); PR B sealed Quartus Pro 26.3 `486sx` build (`15998fdc95aa`, `.fcore` `59030b41`, `-765` ALMs, `-1,333` regs, `-8` M20K, `-12` DSPs, pixel Fmax `152.88 MHz`, `TNS=0.000`, `0` unreviewed signoff findings; DE25 kit HIL pending); exact-artifact DE25 kit HIL for `486dx` and `fes.pcp5` presenter removal + native capture pending |
| DE25 standalone Linux `fes.spectrum` (`48`/`128`/`plus3`/`pentagon`; bare-metal `native48` unchanged) and standalone Linux `fes.c64` (`pal`, `384x272` `FVI1`; bare-metal `nativepal` unchanged) CPU HDMI capture-to-scanout via optional `fes.capture.de25-native` 1.0 (`fes.computer` 1.0, `fes.fabric.de25-hps-window` 1.0, `fes.memory.hps-ddr` 1.0; `fes_de25_raw_capture` + `fes_de25_hps_window_capture` -> `FVI1` ring + `fes_de25_min_scanout`) | Host unit (`core_package_test`, `fes_gp_test`, `runtime_test` covering `OfferDe25NativeCapture`, `SupportsCpuHdmiLocked`, `EnsureRetainedComputerSaved` capture-only allowance), FogCast protocol tests (`cpu_hdmi_test.go`), Verilator `scanout/sim.py` (`raw-capture`, `min-session`), `spectrum/sim.py` (all 4 Linux models + `native48`), `c64/sim.py` (`pal` + `nativepal`), and `machine/driver_proof.py` | Exact-artifact Quartus Pro 26.3 seal and live DE25 `TRWU8CBL` kit HIL (`fes.spectrum` merged via PR #354; `fes.c64` tracked on active C64 CPU-HDMI PR) |
| FES described package admission and GP activation | covered | pending for exact current artifacts |
| GP acknowledged-response settling guard, bounded full-word sampling, fail-closed ACK/signature/MMIO handling and no command replay | covered by host fault-injection tests | none |
| Shared standard FES driver over the DE25 atomic-register transport: bridge validation, one-write submission, HID, live cassette and SAVE acknowledgement | injected register/independent computer-model tests; sticky uncertainty and no session/realignment reset | none; production factory and standard DE25 package admission remain unconnected |
| Simple-game, simple-computer, application ABI | covered | pending |
| `fes.simple-computer` required audio declaration, exact live bit 4, and ADV7513 packet policy | covered by host tests | SG-1000 exact-artifact audio pending |
| Menu-display GP, idle lifecycle, granted-slot presentation (fes-window grant of both slots, back-slot begin, write-back of the written regions before submit, revoke before a core owns the window and on a failed present), selected startup, frame/mutation admission, lifecycle wait from begin to commit, bounded underflow reactivation, and periodic idle scanout/link-health checks that preserve the same-loss latch across unreadable ADV7513 samples | covered by host tests with injected driver calls and real local descriptor exchange | [Kit A diagnostic](https://github.com/DeanoC/fes/pull/959#issuecomment-6316246790) 2026-10-21 of bundle `692e511e` (runtime `16bdf0ce`, image `5af6162b`): Home, Library, rooms and Settings matched baseline HDMI captures (17 of 22 steps byte-identical, the rest differing in build text or room overrun timing), and Pong launch and Stop returned to a redrawn Home; the 2026-09-28 [presentation](../../../docs/validation/2026-09-28-native-menu-kit-presentation.md) and [launch/Stop](../../../docs/validation/2026-09-28-menu-frame-mutation-kit2.md) diagnostics cover the retired copy path; exact product image acceptance pending |
| Menu-blitter selection (minor 1 or later only), grant sizing (80 MiB), CPU frames until its first list and only lists after, command-list uploads and write-back, idle admission, completion polling and slot submission | covered by host tests | exact-artifact kit HIL pending, including target `mmap` of the 80 MiB grant |
| Sealed splash and fixed ADV7513 video, with power-up (`0xD6 = 0xC0`, `0x41 = 0x10`) before fixed/packet writes, ADI fixed register `0xF9 = 0x00`, and a −0.8 ns input clock delay (`0xBA = 0x20`) | covered by host tests (`adv7513_test`, `video_recipe_test`, `video_test`) | host-tested only for the power-first/`0xF9 = 0x00` sequence; exact-head kit acceptance pending. Prior ADV7513 recipe: [Kit A diagnostic](../../../docs/validation/2026-10-23-hdmi-input-clock-delay.md) 2026-10-23 of runtime `27d131a5` merged locally with #1001's `e5bd594a` (image `88e85ec5`): the idle display and six Spectrum, ZX81 and C64 archives held the HDMI link for 30 s each with `0xBA` read back as `0x20`, including the +2A/+3 archive that dropped it 14–15 times in 20 s with no delay; kit B, the other cores and the delay margin unchecked |
| Gamepad and controller/keypad ports | covered | pending |
| Blob/stream media and firmware | covered | pending |
| Mid-session ZX81 tape blob (no hold-reset) | covered | pending |
| Simple-computer session HDMI plane (premultiplied blend), bound show/return, focus neutralization, granted-slot frames revoked on hide, and fault isolation without reprogramming | covered by host tests | combined ZX81 exact-artifact acceptance pending |
| Described-core library persistence and retry | covered | pending |
| Format-3 ROM-map inspection and receipt-bound activation | covered | none |
| Format-4 two-ROM receipt-bound activation through production adapter | covered | [Coleco synthetic diagnostic](../../../docs/validation/2026-09-26-coleco-megacart-two-rom-hil.md); appliance acceptance pending |
| Static ZX81 bus 1.0/2.0 and Coleco composition | covered | pending |
| Library Coleco video/CPU parts with required core-data root and namespace admission before programming | covered by host tests, including metadata-only native/raster namespace preflight, package/record rejection and unchanged native standalone-load guards | [Kit 2 raster normal-library diagnostic](../../../docs/validation/2026-10-02-video-library-kit2-hil.md); [native factory exact-image acceptance](../../../docs/validation/2026-10-03-native-video-factory-kit2.md) at `6ed1dad4`: Direct/Scanlines with and without SGM, open media, persisted preferences, captured video/audio and Stop/relaunch |
| Explicit volatile Coleco video/CPU developer parts: inspect, typed identity, retained-file admission and existing programming lifecycle | covered by host tests | [Kit 2 exact-artifact diagnostic](../../../docs/validation/2026-10-02-video-parts-kit2-hil.md): direct/scanline with and without SGM, media, Stop/relaunch; appliance acceptance pending |
| Native Coleco 256 by 192 indexed developer parts: distinct socket/layout binding, mandatory video part, and uncomposed-load rejection before mutation | covered by host tests | [Kit 2 native diagnostic](../../../docs/validation/2026-10-03-native-video-parts-kit2.md): linked Direct/Scanlines, HDMI video/audio, Stop/relaunch and vacant-load rejection; [factory image and native SGM acceptance](../../../docs/validation/2026-10-03-native-video-factory-kit2.md) for its exact image, compositions and open ROMs |
| `fes.computer` admission, identity, firmware ROM activation and persistence words/layout pairing before programming, including volatile developer loads | covered | none |
| `fes.computer` 1.1 fixed-profile ATA disk without machine settings (PC286) | Native host test covers launch, sector write, Stop, per-game isolation and restore | DE10 acceptance pending |
| `fes.computer` 1.1: identity word 16, the per-game `fes.pc386.machine` record, the wall-clock seed, and input-fault capture of the record with no ATA disk declared, with an empty ATA unit and with a bound disk on a poisoned mailbox | covered by host tests and the shared 1.1 fixture, including fresh record capture after failed-save recovery without a host input recipe | pc386 exact-artifact acceptance pending |
| `fes.pc386.machine` launch: guest RAM (window `0x04000000`, 16 MiB) and VRAM (`0x00800000`, 256 KiB) zeroed through fes-window grants while held, before the record restore, only with `fes.memory.hps-ddr`; an unsynced kit clock (before 2026-01-01) sends the record's last valid CMOS time or 2026-01-01 12:00:00 | covered by host tests with a scripted window, including the record clock's BCD/binary and 12/24-hour decoding | Kit B on the PR bundle (#1499): every guest region zero at INT 19h after a filled run, about 1.5–2 s per launch; synced clock unchanged; the unsynced path is not run live on a kit |
| `fes.media.ata-disk`: complete window load with delta chunks and CRC commit, regular-file base admission without blocking on FIFOs, fixed while running, dirty-chunk save at Stop/fault cleanup and manifest publication; empty-unit insert/eject rejection retains package persistence | covered by host tests with a scripted window and the shared 1.1 fixture | pc386 machine diagnostic (Phase M4) pending |
| `fes.media.pc-floppy`: pc386 A: and B: launch and live insertion, save before eject, and post-eject record errors reported in the `media_data` phase | covered by native media tests (both DE10 static ATA and DE25 paged ATA + HPS window lifecycle) | Kit B F3 launch and live-swap smoke on #2101; DE25 (`486sx`/`486dx`) J8G validation pending. Post-eject record failure has host coverage. |
| `fes.computer` HID keyboard rows and controller ports; key/modifier row ordering | covered by software tests; row snapshots remain non-atomic | hardware acceptance of the updated ordering pending |
| Runtime-instance-bound keyboard matrix and HID writes | host protocol and lifecycle tests cover instance, package and generation matching and failed startup | no new hardware support claimed; exact-artifact kit acceptance remains pending |
| `fes.computer` live media units (insert/eject without reset hold) | covered | none |
| `fes.computer` Spectrum snapshot metadata reported from declared optional interfaces | covered by runtime activation tests | none |
| `fes.computer` Spectrum disk on media unit 1 beside the unit-0 cassette: discovery, admission with the cassette and HPS DDR, and unit-addressed transfers | covered by runtime and mailbox simulation tests | none |
| Computer media-unit admission, including ZX81 insert/eject and SAVE capture/acknowledgement, uses the existing bounded frame fence; SAVE retains frozen dirty bytes until durable-host acknowledgement and blocks Stop while pending | host tests cover in-flight frames and stale package-generation rejection before insert/eject/capture/ack hardware calls | none; exact-artifact hardware acceptance pending |
| `fes.computer` session HDMI plane (premultiplied RGBA blend, picture rectangle, show/return, HID neutralize, submitted frames, no reprogram on close) | covered by host tests | none |
| `fes.application` session HDMI plane (premultiplied RGBA blend, show/return, controller-port release, single-gamepad focus gate with held-input suppression through release, no reprogram on close) | covered by host tests | pending |
| Atari ST exact 720 KiB `.st` unit-0 disks, live insertion/ejection and single socket bus composition | covered by host tests | none |
| PC/XT exact 360 KiB read-only unit-0 disks, 1.1 capability discovery and session-preserving insertion/ejection | covered by host tests | none |
| DE25 PC/XT (`fes.pcxt-dos`): format-3 `fes.fabric.firmware-upload` of the exact 73,728-byte BIOS/CGA/MDA-font image on `fes.computer` 1.1 (other DE25 machines stay 1.0), writable unit-0 floppy with `fes.media.pcxt-floppy-write` restored from its bound library disk before CPU release, `fes.persistence.words` 1.0 and `fes.pcxt.machine` 1.0 per-game video card/phosphor settings, and that binding reported in active capabilities | covered by host tests, including the DE25 firmware-machine durable-media binding regression | J8G HIL diagnostics on DeanoC/fes#2069: FreeDOS boots to `A:\>` from the bundled disk; full hardware acceptance pending |
| Atari ST sector writes, frozen snapshot and explicit library disk records across Stop/eject/replacement, with binding retirement after successful menu/splash programming and same-daemon relaunch | covered by simulations and host tests, including save-failure ownership retention and removal of crash-orphaned save temporaries and write probes when the namespace is opened | none |
| Multi-slot Apple II slot-bus composition (socket set provisional) | covered | none |
| Multi-slot Spectrum edge-bus composition and `.tap` unit | covered | [48K BASIC ROM-link diagnostic](../../../docs/validation/2026-09-28-spectrum-basic-kit.md); keyboard, tape and cards pending |
| Initialized machine-ROM bitstream | covered | pending |
| Explicit contained RBF diagnostic and recovery | covered | diagnostic only; pending |
| `fes-gp-v1` bridge release after user mode; SDR FPGA ports only after `fes.memory.hps-ddr` identity and mirror match, on a boot whose U-Boot core latched the layout | covered | diagnostic 2026-09-27 (port release; boot capture pending) |
| Startup load of the release's `fes-window` driver with the `fes.memory.hps-ddr` window; a loaded copy kept only on matching version and window, otherwise replaced, or reported busy while in use; a failure is logged and startup continues | covered by host tests | [Kit A diagnostic](https://github.com/DeanoC/fes/issues/949#issuecomment-6310766923) 2026-10-21 of a dev driver build (grant, cached draw, clean, revoke); runtime load of the bundled driver pending exact-artifact acceptance |

The DE25 `fes.ramtest` standard-shell contract admits a ROM-less board-SDRAM
test. Exact-package build, seal and J8G HIL remain pending; it does not test
either LPDDR bank or establish analogue or board-level qualification.

Static DE25 dispatch is an unfinished, default-off feature. `ENABLE_DE25_STATIC=1`
selects the declared format5/standard-ZX81 pair for qualification. The
contract requires optional ZX81 bus 2.0 alongside the nine required computer
interfaces; discovery advertises that socket only with the matched programmer.
The lifecycle retains/rechecks both images, requires a cold-start-capable programmer,
loads base plus persona before ordinary identity/display/Start, and uses Stop
before a new selection. Default builds, DE10 and unmatched kernels refuse it.
No physical acceptance or timing qualification is claimed for this feature.

Conventional Main launches, raw game profiles, protocol 1 and MiSTer package
activation are retired. Existing catalog/cache/save files are not migrated or
deleted by this cleanup. The dated
[Mega Drive baseline](../../FogCast/docs/hardware/native-megadrive-baseline.md)
remains historical evidence for its old runtime/image, not acceptance of this
package-only integration. Acceptance requires one designated-kit lease and
exact runtime/package/image identity for startup, launch/media/input,
replacement, Stop/relaunch, persistence and contained recovery.

Initial ST library floppy on format-3 ROM activation has host software coverage
and an [exact-package Kit A automatic-boot diagnostic](../../../docs/validation/2026-10-06-atari-st-auto-boot.md). Optional `initial_media` admission validates exact disk identity, writable
contract and durable record before mutation; upload/restore and ready
confirmation precede the first execution release. Tests cover retained source
bytes, same-namespace outgoing save refresh, malformed/corrupt preflight,
failed-save ownership and failed upload without release. Host regressions also
verify that ST never starts the legacy gamepad worker and rejects a required
legacy `fes.gamepad` declaration before programming. The ambiguous-Start
follow-up has host fault-injection coverage for accepted release with unavailable
acknowledgement, save-before-idle, and retained ownership after capture or durable
publication failure; it does not relabel the earlier hardware artifacts. The diagnostic verifies
fresh and saved-disk AUTO execution with full payload comparisons in one daemon
lifetime. Assembled appliance acceptance remains pending.

Required `fes.media.atari-st-floppy-geometry` 1.0 permits the 12 uniquely sized
raw ST layouts with 80–82 tracks, one/two heads, nine/ten sectors and 512-byte
sectors (368640–839680 bytes). Discovery proves capability bit 10 and exact
extended live limits. Nonlegacy immutable bases require matching BPBs; saved
records use minor 1, retain guest BPB edits, and must match the base length
before restore. Legacy 737280-byte behavior and minor-0 bytes are unchanged.
This extension has software coverage; no new hardware acceptance is claimed.

The selected DE25 MENU profile and CoreDriver use the shared NativeHardware start/stop lifecycle. A sealed startup MENU is the first programmed idle image. MENU/computer overlay changes verify the outgoing configuration; a retained peer mapping prevents replacement. The later managed ABI3 diagnostic deploys these paths and passes the named catalog, BASIC/media, software replacement and ordinary reboot checks. Current stock-tuple runtime-loss checks above pass verified inherited-configuration retirement and fresh MENU/ZX81. Arbitrary failed-upload recovery, broader unexpected-death cases and full normal-kit acceptance remain open.

The experimental DE10-Nano profile `mister-megadrive-v1` accepts the pinned
20260603 Mega Drive release. Its cartridge trial uses a single gamepad and a
linear cartridge up to 4 MiB through the media stream interface. Hardware acceptance is tracked in FES #2403.

On 2026-11-28, Kit A passed a Tenfoot save, Stop to MENU, relaunch and in-game
load with *Duke Nukem 3D* (Brazil), a 4 MiB RA F8 20 parallel SRAM cartridge.
The cartridge digest was `5bf6f73fe1d7af1d79d995936adbcb11b2cdfb4d664e77616a3c37a010c12c14`.
Runtime source `74bc2342a8af7be4f04fc40afdeb279cdad627d1` ran in kit
bundle `f359d737c574469f145ff31a3edfc597cc2045458dd71eeca25c878099f5a1fe`
with package `df7ad4eb534510c16095ec9c67f2e4869a361d60cb23a21e3fe5823ff6ad67d4`.

The first launch had no saved record and the game's Load command reported no save.
The player moved, fired and saved at 39 rounds. Stop published the 64 KiB
SRAM payload with SHA-256 `e0e4578b9552bd58b6b3126b66de53e6ca8af1902e2feb47c7d7a312f9f478d2`.
The runtime reported idle with MENU available. A fresh Tenfoot launch across a
private host restart restored the same room view, 100 health, zero armor and
39 rounds through Load Game. One further shot reduced ammunition to 38. HDMI
video, stereo audio and remote gamepad input were observed on physical hardware.

*Triple Play '96* also booted and accepted input. Its season changes produced
no durable SRAM record on this core. Its matching header alone does not establish
mapper compatibility. EEPROM and other cartridge save protocols remain unqualified.

Runtime recovery also attempts to save bound cartridge SRAM after an input
fault. A save visible after a directory sync failure can be retried. The
hardware run below exercised ordinary Stop and relaunch.

Kit A evidence includes the [run receipt](../../../docs/validation/megadrive-sram-kit-a-2026-11-28/receipt.json),
[Save confirmation](../../../docs/validation/megadrive-sram-kit-a-2026-11-28/game-saved.jpg),
[loaded position](../../../docs/validation/megadrive-sram-kit-a-2026-11-28/game-loaded.jpg)
and [gameplay with audio after Load](../../../docs/validation/megadrive-sram-kit-a-2026-11-28/after-load.mp4).

The experimental DE10-Nano profile `mister-sms-v1` selects the pinned
upstream SMS_20260823 release. It provides one controller and a raw SMS
cartridge stream up to 512 KiB.

On 2026-11-29, Kit A ran the upstream binary from Tenfoot with the FES
interactive SMS test cartridge. HDMI showed the controller indicators and
carried the 440 Hz diagnostic tone on both channels. The indicators changed
in response to remote directions and both Fire buttons. Stop returned the
runtime to MENU, and Tenfoot launched native FES Pong on the same bundle.
The baseline was restored and the kit was released.
[Kit receipt](../../../docs/validation/mister-sms-kit-a-2026-11-29/receipt.json) ·
[HDMI capture](../../../docs/validation/mister-sms-kit-a-2026-11-29/sms-video-audio.mp4) ·
[Controller held](../../../docs/validation/mister-sms-kit-a-2026-11-29/sms-buttons-held.jpg) ·
[Controller released](../../../docs/validation/mister-sms-kit-a-2026-11-29/sms-buttons-released.jpg) ·
[Native Pong](../../../docs/validation/mister-sms-kit-a-2026-11-29/native-pong.jpg)

The experimental DE10-Nano profile `mister-gameboy-v1` selects the pinned
upstream Gameboy_20260603 release. It accepts 32 KiB DMG and CGB-only
ROM-only cartridges and one gamepad through Tenfoot. The MBC1 battery path accepts the
64 KiB monochrome ROM geometry with 8 KiB RAM for bound library launches.
It restores the ROM-bound battery RAM on launch and persists changes on Stop.

The experimental DE10-Nano `mister-snes-v1` profile selects the pinned
SNES_20260823 upstream RBF. Its bounded cartridge path accepts headerless
NTSC LoROM with plain ROM or 8 KiB of battery RAM. Kit A verified the
two 32 KiB LoROM diagnostics, including HDMI color, sound, twelve controls,
MENU-to-Pong and battery save/reload.
[Kit A evidence](../../../docs/validation/mister-snes-kit-a-2026-11-29/README.md)

The experimental DE10-Nano `mister-nes-v1` profile pins NES_20260823.
The adapter accepts a bounded NTSC NROM and NES 2.0 MMC1 battery path.
Kit A verified HDMI color and stereo audio, all eight controller inputs,
Stop to MENU and native Pong on one bundle, and an 8 KiB MMC1 save and reload
using the two 40 KiB PRG-plus-CHR diagnostics on source `b548c0ca5`.
[Kit A evidence](../../../docs/validation/mister-nes-kit-a-2026-11-29/README.md)

The experimental DE10-Nano `mister-pce-v1` profile selects
TurboGrafx16_20260603. It accepts headerless PC Engine HuCards through
Tenfoot and uses the kit's onboard DDR3. Kit A verified HDMI color and stereo
audio, all eight standard pad inputs, Stop to native MENU and native Pong on
the same bundle. The separate 32 KiB HuCard backup diagnostic verified Stop,
fresh Tenfoot launch and 2 KiB internal BRAM readback on source `485f05c0b`.
Both cycles preserved byte-identical persisted BRAM and the kit returned to
its baseline image and software bundle.

[Kit A evidence](../../../docs/validation/mister-pce-kit-a-2026-11-30/README.md)

The CD diagnostic uses the same stock RBF and an explicitly assembled
library blob containing one Mode 1 data track and local Japanese System
Card firmware. Kit A verified System Card boot, RGB video, stereo sound, pad
inputs, Stop to MENU, and native Pong on the same bundle.
[Kit A CD evidence](../../../docs/validation/mister-pce-cd-kit-a-2026-11-30/README.md)

The same profile launches raw PC Engine CD BIN/CUE discs from Tenfoot with
external SDRAM and a local Japanese System Card. It supports raw 2352-byte
Mode 1 and stereo CD audio tracks from one or more BIN files. The bound
disc stream limit is 900 MiB, including the track table and System Card.
Full-size streams require mounted FESDATA3 storage. Disc launches bind
internal 2 KiB backup RAM to the game ID and disc stream digest. A fresh
image has a valid empty System Card backup directory. Kit A booted the
37-track Doraemon disc, drained 166 data sectors, matched three CD audio
tracks over HDMI and returned to native MENU on Stop.
[Kit A BIN/CUE evidence](../../../docs/validation/mister-pce-cue-kit-a-2026-12-01.md)

### MiSTer Sega CD

The experimental DE10-Nano `mister-megacd-v1` profile pins
`MegaCD_20260603.rbf`. The library path delivers a local 128 KiB BIOS and
a content-bound disc with a raw Mode 1 boot track. The driver implements
drive status, data sectors, CDDA, one gamepad and internal backup RAM.
[Kit A Lunar evidence](../../../docs/validation/mister-megacd-kit-a-2026-12-02/README.md)
records BIN/CUE, CHD, controls, HDMI CD audio, MENU, Pong and internal
backup RAM save/load on the identified development bundle.

### MiSTer Game Boy Advance

The experimental DE10-Nano `mister-gba-v1` profile pins `GBA_20260530.rbf`.
It stages an unbound 32 KiB diagnostic, a bound 8 MiB SRAM cartridge, or a
bound 8 or 16 MiB cartridge with 128 KiB Flash or EEPROM inside the reserved
HPS DDR window. The EEPROM record covers the stock core's 8 KiB backup
window. The 16 MiB Pokémon Ruby, Sapphire and Emerald cartridge families
with 128 KiB Flash and an RTC use a distinct Flash-plus-RTC record with the
stock core's extra 512-byte sector. The runtime samples the kit wall clock
before cart release and the core advances its saved calendar by elapsed
seconds after a reload. Other RTC cartridge types remain outside this
profile. The layout and size are checked against the cartridge and bound to
the library game and ROM digest.
