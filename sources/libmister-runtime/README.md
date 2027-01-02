# libmister-runtime

Development lives in the FES repository under `sources/libmister-runtime`.
The former standalone repository is archived.

The C++14 library and local `mister-runtime` daemon own FPGA programming,
physical lifecycle, media/input delivery, and recovery. FES described packages are the only product launch path. DE10 supports `fes.simple-game`,
`fes.simple-computer`, `fes.application` and `fes.computer` through `fes-gp-v1`.
DE25 selects the explicit profiles below. Protocol 2 is the only local socket protocol.

The [DE25 Model 3 loader](docs/support-matrix.md#de25-sega-model-3-fesfabricde25-model3-loader-10--11)
initializes the 128 KiB Backup RAM on every launch. With no RAM save it
starts from zero before applying image data. A saved RAM image takes
precedence over image data. The 93C46 EEPROM has its own save file.

The `de25-linux-dreamcast-v1` CPU HDMI package supports [library Play](../FogCast/docs/core-package-library.md#dreamcast-gdi)
with staged private firmware and a read-only GDI. A package entry boots
the BIOS with the drive empty. The local diagnostic launcher also takes
separate files or `--no-disc` in the GDI position.
The Linux drive answers GET SCD in raw and formatted Q modes. It derives
the Q position from the mounted track and current sector.
During play the disc service also checks the loader for memory faults. A fault
retires that session and starts a return to MENU. After status confirms
`idle`, select the same title or use the local launcher for a
cold start. In-game progress in memory is lost. No failed write is retried.
For a guest screenshot on a build offering FBR1, use the local
`dreamcast_framebuffer` request through `make de25-framebuffer` and the
[claimed-kit procedure](../../docs/de25-kit-hil.md#dreamcast-framebuffer-diagnostics).
Only the disc worker accesses the loader cursor during play. Do not start a
second MMIO reader. Use HDMI to inspect scanout or record live physical output.

The WIP input recipe forwards the virtual gamepad's left stick to Maple,
keeps D-pad input separate, and centers the stick when input retires.
The HPS boot path reports Q subcode and advances CD-DA on the drive
clock. The boot loader owns the two offsets used by the standalone
player for PCM writes.

The package reader recognizes format5's sealed full base and default empty
persona, retains both open artifacts and rechecks their exact bytes. Its package
identity matches FogCast's three-member identity and shared conformance corpus.
The `de25-linux-static-computer-v1` pair is declared but disabled by default.
Qualification builds set `ENABLE_DE25_STATIC=1`; default builds reject it before
hardware access and do not advertise it. The enabled build also requires a
programmer prepared against the matched cold-start kernel contract. Both empty
and selected format2 partial assets use the existing composed-core request;
plain or monolithic loads are refused. Admission independently checks the exact
package/base/build/frozen-root bindings and recomputes the receipt. Launch
rechecks retained files before quiesce, calls the owned two-image programmer,
then follows the shared driver identity, allocated display and Start lifecycle.
Programmer failure prevents that Start and uses existing failure handling.
Stop returns through ordinary MENU replacement; a new selection requires idle
and another full base. No live persona command is added. This feature is not
physically qualified and ordinary factory builds leave the flag off.

The Makefile records the flag as a dependency of production objects and directly
compiled tests. Changing it in one build directory rebuilds its consumers;
concurrent configurations require separate `BUILD_DIR`s.

Production hardware construction selects the board before constructing physical
adapters. DE10 requires ARMv7 and the exact FES Cyclone V device-tree identity.
DE25 requires AArch64 and the exact Terasic Agilex5 model/compatible properties,
then the existing exclusive maintenance flock, matched running-kernel receipt,
root-only permanent owner and Linux DMA ABI3. Unknown or malformed identities
fail before preparation. The same production wrapper and NativeHardware lifecycle
serve both boards; DE25 constructs no Cyclone V manager, fixed DDR window or
Linux I2C recipe. Its fes.memory.hps-ddr is a per-session window the kernel owner
allocates (window ABI 2, fes.fabric.de25-hps-window): offered only where the
owner reports exactly that ABI, programmed with the window's overlay child, opened
after identity while the machine is held, and released by `WINDOW_REVOKE` then
`OWNER_WINDOW_REAP` before anything else is programmed. A kernel that reports
window ABI 1 lacks `OWNER_WINDOW_REAP`, so the runtime offers no window on it and
refuses window machines at admission; DE25 images need the matching ABI 2 owner
kernel. The daemon keeps its unavailable adapter on preparation failure.
AArch64 compilation does not establish physical support.

DE25 configfs submission runs in an owned worker so a blocked write or close
does not hold the caller past its deadline. Timeout retains the immutable
firmware, search override and uncertainty; the worker retains copied overlay
bytes, its descriptor and a duplicate physical lease until actual retirement,
even after manager destruction. No retry or reset follows timeout. This bounds
the caller while the process and scheduler remain responsive; it cannot cancel
a kernel/secure-firmware stall or qualify physical failed-upload recovery.

The DE25 production computer client uses resource-relative registers. Its shared
MMIO adapter adds the audited CPU resource base `0x20010300`, permits only the
seven computer-register reads and one full-word GPO write, and orders accesses.
The maintenance CLI uses that same adapter. The computer client reports protocol-2
`transport` and `request` phases so an identity failure remains readable by the
agent after the runtime restores MENU; private DE25 phase names are not wire values.
The first managed catalog trial exposed the missing address translation and
invalid error phase. The [managed native integration diagnostic](../../docs/validation/2026-11-04-de25-normal-zx81/README.md)
now passes ordinary catalog Play/Stop, HID BASIC editing and cassette reload
on the recorded ABI3 image and software bundles.

DE25 active capabilities include the selected driver's live tape-unit report,
including its limits and ready/empty state. MENU and idle report no computer
units. This uses the same driver observation as media insertion and ejection.

The shared `FesGp` client also has an explicit DE25 atomic-register transport
for the standard-core port. It consumes the same resource-relative MMIO adapter,
validates bridge identity/status/fault and retained words, and submits one word
per command. Standard HID, live cassette and SAVE behavior use the existing
`FesGpCoreDriver`. Transport uncertainty cannot be cleared by BeginSession or
Realign. The production factory selects this shared driver for the explicit
`de25-linux-computer-v1` profile. Its standard ZX81 contract requires video,
HID, controller ports, fixed PCM, cassette/SAVE, session display, shared blend
plane and allocated scanout1.3. It declares no reserved HPS DDR window. The
existing BRAM profile remains separate; there is no automatic fallback.
Software admission does not establish a sealed standard package or hardware
acceptance. `fes.zx81` also declares `fes.persistence.words` and
`fes.machine.model`, whose words choose the ZX81, ZX80, TS1000 or TS1500 before
the machine starts. It accepts no firmware upload. The earlier one-model packages
(`fes.zx80`, `fes.ts1000`, `fes.ts1500`) load through the same shell.

The same profile also admits the ROM-less DE25 `fes.ramtest` board-SDRAM
test with the standard shell interfaces. This admission does not imply a
sealed package, LPDDR coverage or hardware acceptance.

The `de25-mister-shell-v1` profile runs an upstream-shaped MiSTer core (ADR
0011) behind `fes.mister-shell` 1.x, admitted by `CheckDe25MisterShellContract`
by the interfaces the shell declares, not by core id. `De25MisterShellCoreDriver`
is a generic `hps_io` driver over the shell's registers at
`De25MisterShellCpuBase`: Identify proves the shell (its VERSION offering at
least the minor the package declares, so a 1.0–1.2 package still runs on a newer
runtime), the core magic and a
configuration string read over user I/O, Start releases the core from reset and
Quiesce holds it; the GP exchange uses the shell's GPO/GPI words, one in flight.
A port requires `fes.gamepad` 1.0: the pad reaches the core's joystick 0 (user
I/O 0x02), its directions on upstream's bits 0-3 and each button on the J1 bit
that the core's `jn` line names for it, as Main_MiSTer maps a pad (the J1
names when there is no `jn` line).
The shell publishes the effective digital button names in the optional
protocol 2 status capability `pad_actions`. Keys name logical FES buttons
before conversion to joystick bits. Loading arcade media replaces the
names with those from the resulting game map. Drivers without labels omit
the field. Deploy the runtime and strict protocol reader together.
A port that also declares `fes.gamepad.analog` 1.0 (required) takes the
pad's sticks, triggers and stick clicks (`SetAnalogController`): the left
stick reaches `joystick_l_analog_0/1` (user I/O 0x1a) and the right
`joystick_r_analog_0/1` (0x3d), scaled to -127..127. Its `jn` line may name
`L2`, `R2`, `L3`, `R3` and the right stick's directions (`RS Up`, `RS Right`,
`RS Down`, `RS Left`, pressed past half way), and `/` between several controls
for one core button. For the N64 the left stick is shaped as Main_MiSTer
shapes it, onto the octagon of the console's own stick: 85 along an axis and
69 on each axis of a diagonal (`MisterN64Stick`).
A port that declares `fes.keyboard.hid` 1.0 (required) also takes a keyboard:
`MisterKeyboard` turns each key's press and release into the PS/2 set 2 bytes
Main_MiSTer sends (user I/O 0x05), modifiers first on a press and last on a
release. `hps_io` gives the core one `ps2_key` change a command. A core that
reads the serial PS/2 lines gets the bytes through a FIFO of 31 that loses
everything when overrun, so the driver allows each byte 2 ms and the runtime's
keyboard thread sends what is left over. Keys without a PS/2 code are ignored.
Cores that talk back to the keyboard (`PS2WE`: ao486, PCXT) are not covered.
The file goes to the first file entry that lists its extension, or the core's
first. A file whose type only a drive takes (the first visible `S` entry that
lists its extension) is mounted on that entry's SD slot instead of sent, and a worker
serves the core's sector requests (`MisterDiskImage`). The user's file never
changes: a library game's disk of up to 1 MiB keeps its writes as the game's
save, which the next launch mounts in its place; any other disk is read-only.
Types Main_MiSTer converts first (D64, G64, D71, G71, T64, SCL, FDI, UDI, CUE,
CHD) are refused, and disks cannot be changed while the core runs.
A file goes to a file entry of the core as Main_MiSTer sends it (below). For a core
whose configuration string names SNES, `MisterSnesImage` first does what Main's
`support/snes/snes.cpp` does for a ROM file: a 512-byte block naming the map,
chip, ROM and RAM sizes and region, then the ROM without a copier header,
mirrored up to a power of two. Like Main, it leaves the block empty for a
Sufami Turbo cartridge loaded on its own at offset zero.

The experimental DE25 Linux PC Engine port (`mister.fes-pce`) accepts
a library disc and the user's headerless 256 KiB System Card. An ISO uses
a single Mode 1 data track. BIN/CUE and CHD use a port with `S0,ISOPCD`
and can contain both Mode 1 and audio tracks. The 900 MiB stream limit
includes the card and disc metadata. The runtime keeps the disc read-only
and serves sectors on demand. This launch path does not export backup RAM.
Cartridges still use the ordinary file path.

The experimental DE25 Linux Sega CD port (`mister.megacd`) uses the same
bound `FESMCD1` stream as DE10. Supply a local 128 KiB BIOS and a BIN/CUE
or CHD game through FogCast. The runtime services the drive through the
wide MiSTer shell, mounts internal backup RAM at launch and reads all
8 KiB before Stop. An incomplete read leaves the previous save intact.
The 32X and external RAM cartridge are outside this path.

The PSX core (`mister.psx`) takes a bound library disc through a raw
`FESPSX1` stream (the shared raw-CD track table, the user's 512 KiB BIOS, then
2352-byte sectors) of up to 900 MiB, checked against the bound media digest.
`MisterPsxDisc` does what Main's `support/psx/psx.cpp` does when a disc is
mounted: the BIOS as `cd_bios.rom` (file index 0xC0, so the core boots it for
every region), the track table as Main's `disk_t` (file index 251, region from
the disc's licence sector or game id prefix, reset requested), memory card 1
mounted on SD slot 2, and the disc on SD slot 1. A worker then answers the
core's SD requests (2352-byte CD sectors from LBA 150, 1 KiB card blocks) and
sends the `hps_ext` heartbeat (user I/O 0x34) Main sends on every poll. The card
is the game's persistent record (a formatted blank one the first time); a save
pulses Main's "Save Memory Cards" (status bit 13) and waits for the core's
menu mask to report the save done before reading the card back.
Packages on `fes.mister-shell` 1.0–1.2 select the `allocated_scanout` overlay,
and session display binds through the shell's own DISPLAY/REPLY command channel
(`De25MisterShellDisplay`, one display-plane command in flight). Packages on
`fes.mister-shell` 1.3+ add required `fes.fabric.de25-hps-window` 1.0 and
`fes.memory.hps-ddr` 1.0 alongside optional `fes.capture.de25-native` 1.0: when
`HpsDdrAvailable()` holds, runtime advertises `fes.mister-shell` 1.3 (capping to
1.2 otherwise), selects `allocated_scanout_window` via `ProgramWindowMachine`,
grants the kernel HPS DDR capture window (`RequiresHpsDdr`), negotiates
`fes.capture.de25-native` 1.0 (`IsDe25NativeCaptureTarget`,
`OfferDe25NativeCapture`, `NegotiateActiveInterfaces`), and auto-starts
`CpuHdmiWorker` (`MaybeAutoStartCpuHdmi`: `beam`/`bilinear`/`none`/`stripes=8`)
to decode raw `FV56` RGB565 frames (`fes_mister_capture` ->
`fes_de25_raw_capture_dyn`) into `fes_de25_min_session_display` under
`MENU_CONTROL` index 1 scanout ownership and CPU overlay compositing. A port
whose
`fes/port.toml` names file types also declares `fes.media.blob` and
`fes.media.blob-stream`, both required. The driver then takes a file as
Main_MiSTer sends one picked from that file entry: it reads the
core's OSD mask (user I/O 0x2E), finds that entry in the configuration string
(its slot digit, else its place among its page's visible entries), and sends
the index, the entry's first extension, and the bytes over file I/O 0x55, 0x56,
0x53 and 0x54, as words when the core's `hps_io` is WIDE. The core decides what
it accepts, as upstream. On a shell image of `fes.mister-shell` 1.6 or later
(its VERSION minor), the data words of each 0x54 command (up to 1 MiB) go
through the shell's file burst: the driver writes them in pairs to FILE_DATA,
commits each 1024-word bank with FILE_COMMIT, waits for FILE_READY and for
FILE_BUSY to clear, and fails the transfer on FAULT's file bit. The shell
strobes them into `hps_io` itself, holding for the core's `ioctl_wait` as the
host would. An older image takes the words one GP handshake each. Host tests
cover the driver, the display channel, the file path and admission. The 1.6
burst has simulation coverage and DE25 kit acceptance with the NES, GBA and
Neo Geo ports; a Neo Geo set that took 63 to 79 s over GP handshakes loads in
10 to 15 s.

Arcade cores name no file entry. For them the stream is an FESMRA1 one, which
the host assembles from a MiSTer `.mra` and MAME zips: the driver holds the
core in reset, sends each download to its index, DIP switches last, takes the
MRA's button list in place of the core's, and releases reset. For a port that
declares `fes.arcade.rotation` 1.0 (required), the stream also carries the turn
the MRA names, and the presenter uses it in place of the core's rotation until
the next game or session. The picture's shape stays the core's.

The experimental JTFRAME CPS-1, CPS-1.5 and CPS-2 ports use that file path
for every download and require a nonempty ROM at index 0.
For `mister.jtcps15`, the runtime sends the MRA's EEPROM defaults at
index 2 and restores any saved settings before releasing reset.
For `mister.jtcps2` a library-bound FESMRA1 stream can reach 64 MiB.
The runtime checks the staged file's size, download table and full library
digest before transfer. Unbound media and other arcade streams keep their
32 MiB limit.

A shell image of 1.7 or later built for a port whose SDRAM table asks for
both board chips sets STATUS `SDRAM_TWO_CHIPS`. The Neo Geo driver then gives
P and the sprites 128 MiB instead of one chip's 64 MiB, and, with the core
held in reset for the load, sends Main's `UIO_SET_MEMSZ` (0x31) word for a
128 MB module, 0x8003. On an older image or a one-chip build it sends none and
refuses a set whose sprites end past 64 MiB.

A package's optional `[source]` table (license, repository, revision, optional
upstream repository and revision, notice) is parsed with
`corepackage.validateSource`'s rules and echoed whole in the descriptor, which the
agent compares with the host's. The notice's limit, 16 KiB, counts its JSON
escapes, so a response carrying both the running and an inspected package's
descriptors fits one 64 KiB protocol response.

The same profile admits any machine by the interfaces it declares, not by its
core id (`kDe25MachineInterfaces` in `src/native/de25_core_contract.hpp`; see
ARCHITECTURE.md). Today's packages are `fes.spectrum` (the shell plus
`fes.media.spectrum-tape` 2.0, `fes.media.spectrum-disk` 1.0 and the
`fes.machine.model` 1.0 setting and, optional as on DE10, the controllers that
name the disk formats, `fes.media.spectrum-disk-plus3` 1.0 and
`fes.media.spectrum-disk-trdos` 1.0, and the snapshot classes its cassette unit
restores, `fes.media.spectrum-snapshot`, `-128` and `-plus3` 1.0; a package
without the setting declares at most one controller), `fes.atari-st` (the shell
plus relative mouse and the floppy with its write and geometry interfaces),
`fes.c64` (the shell plus `fes.media.c64-disk` 1.0, with
`fes.media.c64-disk-write` and `fes.media.c64-tape` on the standalone
family package) and
`fes.pcxt-dos` (the shell plus `fes.media.pcxt-floppy` 1.0, its writable
`fes.media.pcxt-floppy-write` 1.0, `fes.persistence.words` 1.0 and
`fes.pcxt.machine` 1.0 on `fes.computer` 1.1). A core that holds a whole machine family adds
`fes.persistence.words` 1.0 and `fes.machine.model` 1.0 (model and memory size,
saved per game and restored while the core is held in reset) on 1.1. The same interfaces under another core id, or in another
combination, are admitted the same way.
Each firmware machine adds `fes.fabric.firmware-upload` 1.0 and uses format 3: an Agilex
bitstream is programmed unchanged and the sealed ROM requirement names the
image its upload endpoint takes (the PC/XT's is the 64 KiB system ROM window,
4 KiB CGA font, and 4 KiB MDA font). Admission takes the declared size up to
the upload limit and the launch checks it against the endpoint's FirmwareInfo.
A package may declare any supported `fes.computer` minor from the lowest that
has its interfaces. An unknown required interface, a missing shell interface,
an interface without the ones it extends, or any other format or version is
refused before programming. The DE25 PC/XT's
writable floppy restores its bound library disk before CPU release and saves
it like the DE10 one; its active capabilities report the binding.
The Atari ST family's `boards/de25nano/atari-st/driver_proof.py` runs this
driver and its DE25 transport against that machine's Verilated RTL. Host
software coverage only; no hardware is involved.

The static format5 variant additionally requires the optional
`fes.expansion.zx81-bus` 2.0 declaration. It retains all nine required standard
interfaces; a missing, duplicated, required or differently versioned socket is
refused. The runtime advertises this socket only with the enabled static
programmer and its matched kernel contract.

DE25 advertises application and computer ABIs in ascending identity order,
as required by the target agent's protocol-2 decoder. The native MENU fixture
exports the production serialized status for an independent agent-client test;
an unordered capability list leaves the agent unavailable even when MENU is idle.

`LinuxDe25FpgaManager` selects the overlay from the described programming
profile: `de25-hps-first-v1` is the BRAM computer, and `de25-linux-menu-v1` is the
allocated MENU application. `de25-linux-computer-v1` and `de25-mister-shell-v1`
select `allocated_scanout` by default, or `allocated_scanout_window` via
`ProgramWindowMachine` when the admitted descriptor `RequiresHpsDdr` (for
example `fes.mister-shell` 1.3+ with `fes.fabric.de25-hps-window` 1.0); the
computer then uses the shared computer control path and the MiSTer shell its own
driver. It retains the actual outgoing overlay bytes before
MENU/computer replacement; an unverified or modified overlay is refused. Firmware
comes from the retained Artifact and is closed before the kernel reads it.
Staging uses the root-only `/run/fes-de25-firmware` directory so the factory
root remains read-only. Under the existing exclusive lease, programming
temporarily selects that directory with the kernel firmware search override;
an unrelated override is refused. Successful completion and failures before
submission restore the empty override. Uncertain submission retains its lookup
path and staged bytes for a potentially late kernel request.
All standard firmware fallback locations must also lack the fixed RBF name;
a stale fallback is refused before programming.
The overlay generator also defines the two static-expansion startup formats:
a base with the deferred-owner marker and an empty child region, followed by
an initial partial persona targeting that child. These formats retain the fixed
completion timeout and use distinct fixed firmware names. They do not select a
production programming profile, admit a package, expose live expansion changes
or open a PR-control resource. The internal `ProgramStatic` startup sequence
checks both selected payload digests before effects, stages the persona, loads
a fresh full base and identifies its untouched cold frozen controller. It uses
the existing `De25PrControl` freeze/configure/identity-probed resume sequence;
its callback applies the child overlay only after confirmed freeze. No display
allocation or guest Start is performed by this programmer. Replacement verifies
both overlays and retained payloads before removing the child and then the
base. An expired deadline after child removal prevents another base operation.
Any programming/control uncertainty retains both images and poisons that
context. Inherited compositions are refused. Static startup requires the exact
contract from the matched running-kernel receipt before effects. The internal
`De25PrMmio` adapter translates the resource-relative protocol to the audited
DE25 CPU address and permits only its eleven identity/status reads and two
command writes. Construction opens no device or mapping. This adapter does not
bound a dead clock/bridge or grant physical admission. `ProgramStatic` owns a
separate Linux mapping for each newly applied base, under its serialized
maintenance lease. Every control access checks that lease, deadline and exact
applied base/initial-persona overlays. The mapping closes before success or
failure returns; failed unmap/close is never retried and poisons the programming
context. Borrowed register injection exists only in test builds. No process-wide
mapping escapes into a later base epoch. Physical clock/bridge qualification, qualified static package production and
physical acceptance remain required; the normal factory build leaves static
dispatch disabled.

The same `LinuxDe25FpgaManager` also implements the two-tier persistent
HDMI+PR shell entrypoint (`ProgramTwoTierSlot` / `TwoTierStatus`, with
`De25OverlayProfile::persistent_hdmi_pr_base` emitting `fes,de25-linux-hdmi-pr-shell`
and `fes-expansion`, `De25PrControl` `allow_core_personas=true`, and
`De25KernelWindowOwner::Release` using `FES_DE25_DMA_OWNER_WINDOW_REAP` with no
older-kernel fallback). It requires `hdmi_pr_shell_contract = "de25-hdmi-pr-shell-v1"`
in the matched running-kernel receipt, hot-swaps core personas without tearing
down live HDMI scanout when base/control identities match, and cleanly tears
down via `ReleaseConfiguration`/`Program` for full-FPGA exceptions (e.g.
Dreamcast). Production package/daemon admission remains closed pending managed
Kit D25 qualification.

For sealed `de25-hdmi-pr-shell-v1` bundles, `OpenDe25HdmiPrShellBundle` validates
directory/entry read-only permissions, no-symlink opening, STA timing sign-off
records, POF0 consistency, optional `signature.json` digest bindings, and SHA-256
digests (`De25HdmiPrShellBundle::Recheck`); daemon `ProductionHardware` further
enforces trusted-root confinement (`/usr/share/mister-runtime/hdmi-pr-shells`,
`/run/fogcast/fesdata3/hdmi-pr-shells`,
`/tmp/fogcast-development/hdmi-pr-shells`) and optional `package_id` binding.
`De25HdmiPrShellSession` coordinates persistent 720p60 scanout startup
(`Start`), live persona hot-swaps (`SwitchPersona`) with `before_resume` HPS DDR
window granting while `fes_pr_control` is verified frozen and GP validation
over `De25PrBridgeMmio` (`0x20010300`, `FesGpTransport::de25_pr_bridge`),
quiesced `StopToIdle`, and full Tier-2 `Shutdown`. `make de25-hdmi-pr-shell` builds
the `de25-hdmi-pr-shell` CLI wrapper over these runtime APIs. `Runtime::HdmiPrShell`
and `mister-runtime` (`hdmi_pr_shell_status`, `hdmi_pr_shell_start`,
`hdmi_pr_shell_switch`, `hdmi_pr_shell_stop_to_idle`, `hdmi_pr_shell_shutdown`,
plus `hdmi-pr-shell-*` CLI subcommands) expose this opt-in session over protocol
2 with automatic Tier-1 teardown before Tier-2 full-FPGA transitions and idle
MENU restoration on `shutdown` / `stop`. Protocol-2 `menu_audio` accepts
strict base64-encoded 48 kHz interleaved stereo signed-16 PCM bursts (1–2048
frames, up to 8192 bytes) and forwards them best-effort via
`Runtime::PlayMenuAudio`: on DE25 PR-shell builds through
`De25HdmiPrShellSession::PlayMenuAudio` -> `FesGp::PlayMenuAudio`
(`try_to_lock`, non-poisoning) over `De25PrBridgeMmio` (`0x0c` magic `0x4d41`
probe + packed `{L, R}` push, `0x08` W1S bit 0 clear), and on DE10 idle
`fes.menu` packages declaring `fes.audio.pcm-s16-stereo-48k` through
`NativeHardware::PlayMenuAudio` -> `MenuDisplayDriver::PlayMenuAudio` using
`OpcodeMenuAudio` (23: `INFO` `0x4d41` probe, `CLEAR`, 1-exchange mono push
or 2-exchange stereo push, then `COMMIT` to start 48 kHz drain). `menu_audio`
leaves `status_.error` unchanged;
legacy 4-interface DE10 `fes.menu`, active game sessions, and `de25_computer`
return `unsupported_interface` (#211).
Partial, failed or late programming poisons the context and retains the
configuration. Software deadlines cannot abort an opaque configfs/SDM call.
On DE25, TERM/INT request a normal server stop. Once socket workers have ended,
an idle MENU shutdown proves kernel drain and the end of peer mappings before
explicitly releasing that daemon's verified overlay and staged firmware. A fresh
daemon can then program its selected MENU. A running computer, pinned peer,
changed artifact or uncertain context refuses this handoff. Destruction and
unexpected process death preserve the configuration. Production restart may
abandon an exact applied allocated overlay only after its staged RBF matches an
admitted outgoing package and its identity-valid retained grant is revoked.
REAP uses the kernel's serialized old-epoch STOP/drain/CLEAR proof, including
bounded waits for a partially drained grant left by file release; cached exposure
or uncertainty never substitutes for that proof. Errors remain sticky and
OWNER_IDLE must prove the end of peer references. The outgoing package
may come from either the factory package directory or the normal agent's sealed
ID-plus-token staging publication; content identity is verified in either case.
A retained computer must also pass live identity and the existing SAVE guard, so
dirty snapshots or uncertain mailboxes remain blocked. The guard is per machine:
a ZX81 must hold no unstored SAVE, an Atari ST no unstored floppy writes, and a
Spectrum, whose cassette is read-only, proves its identity alone. This guard verifies live
identity without fresh-start empty-cassette discovery; a loaded tape remains
untouched and no active driver session is adopted. The existing verified release
then precedes a normal MENU load. Unknown packages, firmware-only overlays and
uncertainty remain refused; no lost guest session is resumed. The
[native lost-process proof](../../docs/validation/2026-11-04-de25-standard-zx81/README.md#native-lost-process-recovery)
records source `7688e7301`: idle and active-ZX81 runtime exits recover in the
same Linux boot, and the replacement group after one agent exit passes fresh
ZX81/UI checks. The agent's initial HTTP recorder failure remains separate.
Whole-load failure bounds and full normal-kit acceptance remain unfinished.
The [dated clean-restart diagnostic](../../docs/validation/2026-11-03-de25-watchdog/README.md#exact-normal-menu-package-and-clean-daemon-replacement)
passes two production-daemon contexts, each with 90 frames and zero underflows,
in one native boot. The later managed diagnostic also passes normal software
replacement and ordinary reboot after Stop and from an active session. Full
normal-kit acceptance remains open; recovery abandons the lost session.

The [programmer diagnostic](../../docs/validation/2026-10-31-de25-runtime-programmer/README.md)
and [shared computer lifecycle diagnostic](../../docs/validation/2026-11-01-de25-shared-lifecycle/README.md)
record their own selected kernel/runtime/core bytes, two loads and BASIC7.
`De25ComputerCoreDriver` implements the exact BRAM computer contract, selected
build identity, HID and tape insert/eject. Launch tape stays held until Start;
live replacement sends no execution/reset command. Its known image has no
tape-write capability and reports saveable=false. These dated results do not
qualify the new factory or MENU path.

`LinuxDe25Menu` supplies the existing MenuMemory and MenuDisplay interfaces from
one kernel allocation. `De25MenuCoreDriver` binds its selected build identity;
Configure waits for HDMI and confirms two complete black frames in slots1/0.
Only then does hardware sequence2 become logical initial sequence0. The
board's video backend asks the selected core driver for readiness, so MENU
never reads the computer endpoint. Subsequent publication uses coherent slots
and actual full-frame completion, without physical addresses, PL310 operations,
frame copies, a GP mailbox or invented execution commands.
On a failed grant poll, remaining deadline permitting, the error also reports
same-generation cached kernel health counters. When available, a separate
versioned cached observation adds the first underflow's raw words, raster,
reader occupancy and maximum request/response gaps. Neither read performs
register access or accepts the failed frame or clears the fault/retirement gate.
The original poll failure remains the error; unavailable or invalid diagnostics
do not replace it. This instrumentation does not establish the physical cause.

The same allocation adapter also accepts an injected standard-core GP display
control. In that mode Configure/Enable/Quiesce use the existing display commands;
frames are published only through the kernel grant. Closing proves kernel drain,
the end of peer references and GP plane quiescence before another allocation.
Failed session presentation logs its original error before cleanup; failed
show/close requests also enter the existing log before a later request can
replace status. DE25 reopen and retired-counter refusals include the observed
state and counter values without changing the retirement gate. This reporting
is needed to investigate the retained post-reboot picker failure at source
`a35f3207a`; it does not establish a repair or new native acceptance.
Reopening allocates cleared storage with hardware front slot0 and restarts its
physical frame sequence, while the runtime's logical completion count continues.
Session status negotiates per-frame mappings, and its first back slot is1 after
each fresh allocation. Focus and machine execution remain in the shared lifecycle.
The shared lifecycle calls BindSession after live identity and before allocation
activation. Production construction supplies the existing GP display endpoint to
that adapter. This path has software coverage only; canonical sealed standard
package production and native acceptance remain unfinished.

The MENU package declares application1.0 with fixed video1.0, menu-display1.0
and `fes.fabric.de25-scanout`1.3. It declares no boot-latched HPS DDR window,
blitter or retained session plane. The runtime's ELF menu-interface records are
the union of its explicit DE10 and DE25 contracts. A selected startup MENU is
loaded directly; the default Start without a package uses the board's splash
recipe, which remains unsupported on DE25.

MENU grants explicitly negotiate per-frame mappings. The UI unmaps before
commit and preparation abandonment, then remaps the same allocation for its
next frame. An unaware peer is refused before fd sharing. Retirement requires
kernel drain and the final peer reference. Failed retirement stays sticky and
blocks programming; descriptor closure cannot authorize reuse. Kernel file
release can attempt its own guarded revocation and retains uncertain exposure.
The [frame agreement](../../docs/validation/2026-11-01-de25-menu-frame-mapping/README.md)
and [lifecycle tests](../../docs/validation/2026-11-01-de25-menu-lifecycle/README.md)
are software evidence at their named producers.

The [allocated DMA hardware diagnostic](../../docs/validation/2026-11-01-de25-read-ahead/README.md)
records three captured frames, full allocation unmap, software reboot and fresh
reload/repetition on its earlier ABI2 kernel. The later ABI3 factory/MENU path
is deployed in the managed native diagnostic linked above. Its catalog, software
replacement and ordinary reboot results qualify only the named artifacts and
conditions. Physical tape SAVE, broader security/reset/failure fencing and full
normal-kit acceptance remain open.

The internal `De25PrControl` diagnostic consumes the generated DE25 PR-control
register contract through an exclusive injected `Mmio` backend and an injected
persona-configuration operation. It validates the selected base identity,
freezes and drains before configuration, and resumes only after the expected
persona's identity response. Uncertain completion permanently poisons the
controller. Native/AArch64 tests and actual-RTL co-simulation exercise this
protocol; they add no device opener, daemon operation, programming profile or
production hardware admission. See the
[shared control contract](../mister-packages/docs/de25-pr-control.md).

The separate native `De25Computer` diagnostic client selects the endpoint's
exact `fes.computer` ABI 1.0, independently of the newest generated family minor.
It uses resource-relative,
ordered 32-bit register operations for `fes.fabric.de25-computer`. It requires
the selected nonzero build ID and exact ZX81 capabilities before hold/run,
full HID state or CRC/chunked tape delivery. Each command has one atomic GPO
write; an uncertain completion permanently poisons the client without replay.
Scripted-register unit tests and the DE25 ZX81 client/RTL co-simulation construct
it. The latter executes the real client natively and under AArch64 QEMU against
the real endpoint and machine RTL. That co-simulation opens no physical device.
Production DE25 construction uses the shared MMIO adapter and explicit
driver/profile described above; the maintenance CLI remains separate from
managed operation.

`make de25-computer` builds an explicit maintenance CLI for an already loaded
ZX81-HPS image on the FES DE25 rootfs. It uses the existing Linux MMIO adapter
with a seven-register read allowlist and only one full-word GPO write address.
The caller supplies the selected boot UUID, full core build ID and audited CPU
resource base. It refuses other architectures, rootfs/model identities and
boot epochs, and holds an exclusive local maintenance lock. `probe` reads only
endpoint ID/version; all controls additionally identify the selected computer.
It neither programs an FPGA nor enables the production daemon. Software
deadlines cannot interrupt a hardware bus stall; the bridge and loaded image
must be qualified and exclusively owned before this maintenance command runs.

The internal `De25PrControl` diagnostic consumes the generated DE25 PR-control
register contract through an exclusive injected `Mmio` backend and an injected
persona-configuration operation. It validates the selected base identity,
freezes and drains before configuration, and resumes only after the expected
persona's identity response. Uncertain completion permanently poisons the
controller. Native/AArch64 tests and actual-RTL co-simulation exercise this
protocol; they add no device opener, daemon operation, programming profile or
production hardware admission. See the
[shared control contract](../mister-packages/docs/de25-pr-control.md).

The separate native `De25Computer` diagnostic client selects the endpoint's
exact `fes.computer` ABI 1.0, independently of the newest generated family minor.
It uses resource-relative,
ordered 32-bit register operations for `fes.fabric.de25-computer`. It requires
the selected nonzero build ID and exact ZX81 capabilities before hold/run,
full HID state or CRC/chunked tape delivery. Each command has one atomic GPO
write; an uncertain completion permanently poisons the client without replay.
Scripted-register unit tests and the DE25 ZX81 client/RTL co-simulation construct
it. The latter executes the real client natively and under AArch64 QEMU against
the real endpoint and machine RTL. It has no physical MMIO backend, daemon
command, programming profile or production factory path;
the ARMv7/DE10 guard above remains the production gate.

`make de25-computer` builds an explicit maintenance CLI for an already loaded
ZX81-HPS image on the FES DE25 rootfs. It uses the existing Linux MMIO adapter
with a six-register read allowlist and only one full-word GPO write address.
The caller supplies the selected boot UUID, full core build ID and audited CPU
resource base. It refuses other architectures, rootfs/model identities and
boot epochs, and holds an exclusive local maintenance lock. `probe` reads only
endpoint ID/version; all controls additionally identify the selected computer.
It neither programs an FPGA nor enables the production daemon. Software
deadlines cannot interrupt a hardware bus stall; the bridge and loaded image
must be qualified and exclusively owned before this maintenance command runs.

Raw RBF loading is an explicit, idle-only hardware diagnostic using
`development-contained-v1`; it does not infer a game, ABI, media, or persistence.
Startup loads the selected sealed MENU first; without a selection, DE10 loads
the sealed splash through the contained programming profile and ADV7513 path.
Each runtime authority reports a fresh instance identity; matrix and HID
keyboard requests must carry that identity and their original package and
generation. The agent and runtime therefore ship together in a matching bundle.
If selected MENU startup fails, DE10 can fall back to splash idle. DE25 refuses
the Cyclone V splash, so a failed MENU still requires recovery. Stop restores
the selected MENU; bounded failure recovery uses the board's idle recipe.
A DE25 MENU package may also be loaded through volatile development
`core-load`; library launches still refuse MENU packages, and DE10 keeps MENU
as an idle configuration only.
A `fes-gp-v1` package
load releases the HPS bridges after the FPGA enters user mode. The SDR FPGA
ports stay in reset unless the package requires `fes.memory.hps-ddr` 1.0,
the boot core latched the shared layout, and the package's verified identity
and live SDR mirrors match that layout. The
runtime contains no Main launcher, conventional game profiles, MiSTer SPI
driver, or general framebuffer service.

The Atari ST home-computer contract uses required `fes.media.atari-st-floppy`
1.0 for exact 737,280-byte `.st` disks on media unit 0 by default. Required
`fes.media.atari-st-floppy-geometry` 1.0 opts into the bounded raw disk layouts
described below. Insert and eject keep
execution running. Optional `fes.expansion.atari-st-bus` 1.0 composes one card
in physical socket 1 through the existing slot-composition path. These paths
have host test coverage; Atari ST hardware acceptance is pending.

Menu-display GP, CPU granted-slot presentation, and blitter command-list
presentation through the fes-window driver have host software coverage;
exact-artifact hardware acceptance is pending. Explicit idle-menu activation
and generation-bound presentation use the existing local socket, which hands
the client one descriptor for the granted slots; the runtime copies no frame.
Required simple-computer, computer and application session-display plus HPS
DDR capabilities reuse that frame path with a separate display generation.
Opening/closing controls the plane without resetting the machine; a session
frame fault disables the plane and retains the active core instead of loading
idle. Launcher focus releases controller ports and neutralizes/gates a required
single-gamepad worker. These paths have host coverage; combined ZX81 and
application exact-artifact hardware acceptance remain pending.
Default startup remains splash unless the image passes an explicitly selected
menu package to the daemon. That menu returns after Stop with a fresh
presentation generation.

Package admission retains validated artifacts before mutation. Activation
verifies live ABI/build identity before input or media controls. Initialized
loads admit that sealed package, and a recomputed cart when one is selected,
then program a separate bitstream whose digest matches the host receipt. The
sealed package id stays the admitted package. Library loads
explicitly bind durable core data; development loads remain volatile. Failed
save publication retains session ownership and captured data for retry.

Hardware-supported package paths: 0.
General package qualification remains pending. The historical
[Mega Drive baseline](../FogCast/docs/hardware/native-megadrive-baseline.md)
records a retired path and does not validate the current package artifacts.

Build and validate with `make all` and `make test`. See
[architecture](ARCHITECTURE.md), [support matrix](docs/support-matrix.md),
[menu presentation](docs/menu-display.md),
[development](DEVELOPMENT.md), [application I/O](docs/application-io.md),
[home-computer I/O](docs/computer-io.md), [stream media](docs/media-stream.md), and
[core persistence](docs/core-persistence.md).

The default build uses `-O2`, including appliance builds. Package admission
hashes every sealed member; unoptimized hashing can exceed the target's bounded
activation deadline for large ROM maps. An explicit `CXXFLAGS` still overrides
the default for diagnostic builds.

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

Format-6 packages (`format = 6`, domain `FES-CORE-PACKAGE-6\n`) use the same
two-member closed `manifest.toml` + `core.rbf` archive layout as format 2 with
optional declarative `[[media.slots]]` and `[[firmware.slots]]` tables (ADR 0016).
`OpenCorePackage` and `RecheckCorePackage` validate both tables, the DE25
contracts (`de25-linux-menu-v1`, `de25-linux-computer-v1`, `de25-mister-shell-v1`)
admit format 6 alongside format 2, and Protocol-2 inspection JSON echoes the
declared slots. For MiSTer shell cores other than PSX, PC Engine, Sega CD, Neo Geo, N64 and CPS-2, `NativeHardware`
also budgets up to 4 MiB (`kMisterBootOverheadBytes`) ahead of the 32 MiB game
payload for `FESBOOT1` boot-ROM envelopes: capabilities advertise 36 MiB,
`ComputerMediaSnapshot::Prepare` accepts up to 36 MiB when requested by the
MiSTer shell, and `LoadMisterShellMedia` enforces the 4 MiB envelope and 32 MiB
payload limits separately so raw streams and game payloads past 32 MiB stay
refused. This path has host software coverage only and adds no hardware
acceptance claim.

For `fes.core` 2.0 (`de25-core-v2`), `FesGpCoreDriver` also implements the full
primitive set: `KEYBOARD_MODE` discovery (preferring HID rows when both mode
bits are set, routing `ServiceKeyboard` with `fes.core` event/status opcodes on
event-queue-only cores), `SetGamepadAnalog`, `SendPointerRelative` and
`SendPointerAbsolute`, writable removable `MediaSnapshot` capture/save/resume
(including odd-byte tails), `Block` storage (`ReadBlockInfo`, `BlockControl`,
`CommitBlock`, `ReadBlockDirty`, plus `block` slot discovery during `Identify`),
and `Persist` state words (`PersistCapable`, `persist_layout`, `CaptureData` /
`RestoreData` / `ResumeData`). `GAMEPAD_ANALOG`, `KEYPAD_STATE`, event-queue
keyboards, `POINTER_ABSOLUTE`, writable removable snapshots, `Block` ops 48..51,
and `Persist` ops 56..59 have host unit and Verilator coverage only; sealed DE25
hardware HIL currently covers the `fes.core-pilot` subset (see
`docs/support-matrix.md`).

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

Atari ST may additionally require `fes.mouse.relative` and
`fes.media.atari-st-floppy-write` 1.0. Mouse packets split signed host movement
without replay after an uncertain ACK. Library disk inserts bind explicit game,
unit and immutable base-image identities; the runtime freezes/captures the
complete disk and publishes the [shared record](../mister-packages/docs/media-data.md)
under the existing durable core-data tree. Raw inserts remain volatile. A busy
guest writer rejects insert/eject; a rejected first insert header preserves the
current disk without a cleanup eject. ST
raster video parts may coexist with the format-3 firmware and CPU expansion,
with separate composition and final ROM-link receipts.

A format-3 writable Atari ST ROM load may carry an explicit initial library
disk. The runtime validates and retains its source and saved record before
programming, restores it while execution is held, and releases only after the
complete disk reports ready. Developer requests cannot supply this library
binding; ordinary ROM loads retain their empty-drive startup. This path has
host software coverage; physical acceptance remains pending.

Required `fes.media.atari-st-floppy-geometry` 1.0 permits the 12 uniquely sized
raw ST layouts with 80–82 tracks, one/two heads, nine/ten sectors and 512-byte
sectors (368640–839680 bytes). Discovery proves capability bit 10 and exact
extended live limits. Nonlegacy immutable bases require matching BPBs; saved
records use minor 1, retain guest BPB edits, and must match the base length
before restore. Legacy 737280-byte behavior and minor-0 bytes are unchanged.
This extension has software coverage; no new hardware acceptance is claimed.

The production library includes the existing JSON parser shared by the daemon
and DE25 kernel-receipt checks. Linking the library does not require a separate
daemon parser object. The exact archive and raw-I/O ownership audits include
the DE25 driver/programmer and retain missing-member negative checks.

The DE25 managed Start waits for the exact fabric1.1 video-ready register
before releasing execution. Missing readiness, reserved bits or a failed read
send no Run command. The board owns HDMI initialization; this read-only gate
adds no Linux I2C recipe. New RTL/driver bytes have software coverage only
until their matching bitstream and board acceptance are complete.

The PC/XT floppy uses `fes.computer` 1.1 extended capability discovery and
`fes.media.pcxt-floppy` 1.0 for exact 368,640-byte images on unit 0. Insertion
and ejection preserve the running session; the runtime checks the live limits
and complete transfer before reporting ready. A package that also declares
`fes.media.pcxt-floppy-write` 1.0 makes that floppy writable through an explicit
library binding, on DE10 (format 2) and on DE25 (format 3 with firmware upload).
The DE25 PC/XT has J8G HIL diagnostics booting FreeDOS from its bound disk
(#2069); full PC/XT hardware acceptance is pending.

The `native_hardware_test --session-display` selection runs the allocated MENU
and retained/fresh-slot session lifecycle regressions without unrelated core
fixtures. It uses injected hardware and is not native-board acceptance.

Default-on DE25 `fes.pc386` CPU HDMI presentation (auto-started at core load
with `beam`/`bilinear`/`none`/`stripes=8` and reconfigured in place via
`cpu-hdmi-start`, `cpu-hdmi-status`, `cpu-hdmi-stop`) requests compact `FVI1` (`INDEX8`) capture
and active-box `crop_960` (`960x720` packed scanout, `-25%` scanout DDR bandwidth
when no Tenfoot overlay is active) via `MENU_CONTROL(1, 7)` (switching atomically
to full `1280x720` via `MENU_CONTROL(1, 3)` when an overlay opens), maps the
kernel owner's capture slots (`FVC1` `BGRX8888`, `FV56`
`RGB565`, and `FVI1` `INDEX8` with 1 KiB palette at `+0x1FF800`) read-only,
scales frames directly into the allocated `de25-dma` session
scanout slots (`PixelFormatPremultipliedRgba`), and stays active across Tenfoot
surround and focused launcher overlays by routing `ShareMenuWindow`,
`BeginMenuFrame`, and `PresentMenuFrame` through an 8 MiB 2-slot `memfd` and
compositing premultiplied `ARGB8888` overlay pixels directly on CPU, reporting
stage timings and frame counters without modifying existing `status` fields. When `--cpu N` is omitted (`cpu < 0`) and any CRT preset (`scanlines`,
`grille`, `shadow_mask`, or `crt_full`) is requested with at least two
Cortex-A76 cores (`MIDR_EL1` `0x41`/`0xD0B`) in process affinity,
`CpuHdmiWorker` pins its primary thread to the highest Cortex-A76 core and
pairs a companion `CpuHdmiBandHelper` thread (with `WindowWriteFence()`
`dsb sy` on helper band completion) on the second Cortex-A76 core (both
attempting `SCHED_FIFO` priority `50` unless `--no-rt` is set). For `--crt none`
(or when fewer than two Cortex-A76 cores are in affinity), `CpuHdmiWorker` runs
single-core on the highest Cortex-A76 core; passing `--cpu N` pins a single
worker thread to CPU `N` with no helper thread even for CRT presets. This
software-first path has host, sanitizer, QEMU, and standalone `/tmp` Kit D25
(`de25-j8g`) Cortex-A76 benchmark coverage; managed Kit D25 (`de25-j8g`)
exact-artifact acceptance remains pending.

For DE25 Format-6 packages declaring `[cpu]` (`abi = "fes.appcore.v1"`,
ADR 0020 Phase 1), `ResolveCoreCpuTopology` resolves the three core-allocatable
App Core slots (`perf1`, `perf0`, `eff0`) across modes `off`, `exclusive`, and
`pipeline` and built-in routines `fes.routine.hdmi_scanout`,
`fes.routine.hdmi_helper`, `fes.routine.usb_input`, `fes.routine.audio_fifo`,
`fes.routine.ata_paged`, and `fes.routine.atapi_cd`. Without `[cpu]`, the
implicit default keeps `perf1 = hdmi_scanout`, `perf0 = hdmi_helper`, and
`eff0 = [usb_input, audio_fifo]`. When a package omits
`fes.routine.hdmi_scanout`, `AllowsCpuHdmiByTopologyLocked` suppresses
`CpuHdmiWorker` auto-start; when `perf0` is `off` or omits
`fes.routine.hdmi_helper`, `ResolveLinuxCpuHdmiSlotPolicy` disables the second
Cortex-A76 helper thread and keeps single-core CPU-HDMI scaling.
`LinuxAppCoreSlotSession` starts non-HDMI slot threads mapped to the resolved
`perf1`/`perf0`/`eff0` CPUs and receives live `SetController` and
`SetKeyboardHid` snapshots (including queued `ServiceKeyboard` updates) to
update its USB input snapshot and reserved chord flags (`Ctrl+Alt+Escape`,
`F12`). Host unit tests cover schema/topology resolution, CPU-HDMI slot policy,
and live input mirroring; exact-package DE25 Linux and bare-metal FesOS kit
qualification remains pending.

Phase 2 extends Format-6 `[cpu]` with `custom:<name>` exports, optional
`scanout_role = "presenter"` on `perf1`, `[cpu.binary]` (`appcore.elf` 3-member
`.fcore` archives with decoupled `package_id` resealing), and
`[cpu.fpga_coupling]` (`mmio_aperture = "core-64k"`, `burst_window`,
`hps_window_slice`, `coherent_bytes`, and `fpga_irqs`). The runtime validates
`appcore.elf` via `src/native/appcore_elf.{hpp,cpp}` (all 7 ADR 0020 §6 rules
plus export checks) and hosts custom routines in an isolated
`/proc/self/exe --appcore-host` worker (`src/linux/appcore_host.{hpp,cpp}`)
using `memfd` arenas, strict `W^X` mappings, `PR_SET_NO_NEW_PRIVS` +
`seccomp-bpf` (`SECCOMP_FILTER_FLAG_TSYNC`), a `2 ms` `SIGUSR1` cooperative
`step()` fuse, a `5 ms` `SIGKILL` force-park, and a `0x400`-byte SPSC
`MediaRing`. Host tests (`core_package_test`, `appcore_host_test`) verify
3-member admission, `seccomp` `SIGSYS` kill on forbidden `openat`, `SIGSEGV`
containment, `2 ms` fuse recovery, `5 ms` `SIGKILL`, and `MediaRing` round-trip. Phase 4
adds the Tier B L3-coherent FPGA↔CPU arena (`fes.fabric.de25-coherent-arena`
1.0, SMMU StreamID `14`, LWH2F `0x10800`, `256 KiB..2 MiB` power-of-two
naturally aligned Normal-WB ISH arena): `src/native/linux/coherent_arena_driver.{hpp,cpp}`
loads `share/fes-de25-coherent/fes_de25_coherent.ko` (`/dev/fes-de25-coherent`,
built by `image/scripts/build-fes-de25-coherent.sh` and staged by
`scripts/kit_software.py --board de25-nano`), allocates a bounded grant FD
(`VM_MAYEXEC` cleared, no DT overlay needed), and passes it to the isolated
`appcore-host` worker via `external_coherent_fd` (covered by
`coherent_arena_driver_test` and `appcore_host_test` cases 17 & 18).

For DE25 packages embedding `appcore.elf` with
`cpu.slots.perf1.scanout_role = "presenter"`, `Runtime::LoadCore` automatically
opens session display (`SetSessionDisplay(true, false)`) and closes it again if
app-core slot startup fails. On Linux, `CreateLinuxCpuHdmiBackend(hardware_,
/*require_capture=*/false)` treats raw-capture DMA window mapping as optional so
procedural/BRAM presenters (such as `fes.appcore-bench`) launch without a
capture window while cores carrying `FVC1`/`FV56`/`FV24`/`FVI1`/`FVD1` raw
capture frames (such as `fes.nds`) map tear-free capture slots.
`FulfillPresenterFrameCapture` serves `source=raw`/`auto` from the FPGA raw
capture slots when available before falling back to presenter scanout slot
pixels, and serves `source=display` from the presenter scanout slot. Custom
presenters publish their active `back_slot` (`fes_viewport_hint_t.back_slot`)
and dynamic bottom-screen touch rectangle (`fes_presenter_touch_rect_t` at
`shared_mem + 0x400`), consumed by `AppCoreSlotManager::MapNdsTouchPixel`.

For `pc386` packages declaring `fes.pc386.machine` `1.0`, `TsfMpu401Sink`
(backed by vendored MIT-licensed TinySoundFont in `third_party/tinysoundfont/`)
plugs into `Mpu401Service` to synthesize General MIDI at 48 kHz stereo (`-3.0 dB`,
32-voice cap, channel 10 drum bank 128, GM/GS/XG SysEx resets). `load_library_core`
accepts an optional `"midi": {"enabled": bool, "soundfont_path": string}` object.
An explicit `soundfont_path` is parsed and retained inside `PreparePc386Midi`
during admission, so malformed `.sf2` files fail closed before quiescing or
reprogramming a running core. When `soundfont_path` is omitted, the runtime
auto-discovers `/media/fat/fogcast/soundfonts/default.sf2` (or the first
lexicographical `*.sf2`), logging and falling back to a silent sink if absent
or unreadable. Host unit tests (`mpu401_tsf_test`, `protocol_test`,
`native_hardware_test`) pass; exact-head DE10/DE25 software HIL runs against
the merged PR #692 MPU-401 `.fcore` packages.

For DE25 `pc386` packages declaring optional `fes.fabric.pc386-net` `1.0`,
`Pc386NetService` services the paravirtualized Ethernet frame ring
(`0x300`–`0x30F`, IRQ 10, HPS DDR window `[0x025A0000, 0x025C0000)`, 16-slot TX
and RX rings, paired with the Crynwr DOS packet driver `FESPKT.COM`).
`load_library_core` accepts an optional
`"net": {"mode": "off"|"nat"|"ipx_client"|"ipx_server"|"udp_l2", "remote": string, "listen_port": uint16, "mac": string}`
object. Mode `nat` provides user-mode ARP, DHCP (`10.0.2.15/24`, router
`10.0.2.2`, DNS proxy `10.0.2.3`), ICMP echo (local + unprivileged
`SOCK_DGRAM` `IPPROTO_ICMP` fallback), and non-blocking UDP/TCP NAT flows.
Modes `ipx_client` and `ipx_server` speak the wire-compatible DOSBox `IPXNET`
UDP protocol across Ethernet II (`0x8137`), raw Novell 802.3, and 802.2 LLC
frames; `udp_l2` tunnels raw Ethernet frames over UDP. Host unit tests
(`pc386_net_test`, `pc386_net_service_test`, `protocol_test`,
`production_hardware_test`) and Verilator co-sim (`net_bridge_tb`) pass;
exact-head DE25 kit HIL (`FESPKT.COM` + `NETTEST.COM`) is pending.
For DE25 `pc386` packages declaring the optional `fes.fabric.pc386-serial` `1.0`
interface (64 KiB persistent non-cacheable RW window at `0x02580000..0x0258FFFF`),
`Pc386SerialWindow` (lock-free TX/RX ring and modem-line view), `HayesModem`
(pure AT command state machine with guard-time `+++` escape and incomplete-escape
flush), and `Pc386SerialService` (dedicated non-blocking POSIX TCP worker with
off-mutex async hostname resolution and pending-call disconnect monitoring) bridge
COM1 (NS16550A at `0x3F8`) in four modes: `off`, `modem`, `tcp_client`, and
`tcp_listen`. `load_library_core` accepts an optional `"serial"` object
(`{"mode": string, "remote": string, "listen_port": uint16, "turbo_baud": bool}`)
validated and bound in `PreparePc386Serial`; cores that do not declare
`fes.fabric.pc386-serial` reject any mode other than `off` before quiescing or
reprogramming a running core. Changes take effect on the next core launch.
Host unit and ASan/UBSan tests (`pc386_serial_test`, `pc386_serial_service_test`,
`protocol_test`, `production_hardware_test`) pass and DE25 `core+sw` smoke HIL
passed on `724dd0565`; live COM1 `COM1TEST.COM` end-to-end modem/TCP hardware
acceptance remains pending.
