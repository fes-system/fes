# Described FPGA core packages

Which packages exist, their ABI and their standing are
[core status](core-status.md). This page is how to build, inspect, install
and select one. For persistent Pong settings and best rally, see
[core persistence](core-persistence.md).

Dreamcast on DE25 uses a separately installed `fes.dreamcast` CPU HDMI
package. See [GDI and firmware setup](../sources/FogCast/docs/core-package-library.md#dreamcast-gdi)
for Linux or [the shared SD layout](../platform/embedded/fesos/nativefabric/README.md#dreamcast-on-de25)
for FesOS. The [board project](../sources/misteross/boards/de25nano/dreamcast/README.md)
describes the FPGA build. Keep personal firmware, flash and media outside the package.

The locked idle core is the in-tree misteross seal
`sources/misteross/sealed/fes-splash.rbf`. It is installed twice: FAT
`/idle.rbf`, which U-Boot programs at boot (`core=idle.rbf`), and rootfs
`/usr/share/mister-runtime/idle.rbf`, which the runtime loads for Stop. Attract and rooms are not that
bitstream; see [Idle MENU → rooms](idle-menu-rooms.md).

The recipe registry supports the described DE10 HIP/nextpnr producers
(`fes.menu`, `fes.pong`, `fes.coleco`, `fes.sms`, `fes.sg1000`, `fes.apple2`,
`fes.c64`, `fes.spectrum`, `fes.riscv`, `fes.ramtest` and
`fes.atari-st`), the DE10 Quartus Lite producers for `fes.zx81`, `fes.pcxt-dos`, `fes.pc286` and
`fes.pc386`, and the DE25 Quartus Pro 26.3 producers (`fes.menu`, `fes.zx81`,
`fes.spectrum`, `fes.atari-st`, `fes.c64`, `fes.pcxt-dos`, `fes.ramtest`,
`fes.pc386`). The default
target-image selector installs the closed package set containing only
`fes.menu` display firmware. All playable systems are installed
independently. The first-party catalog excludes SMS and SG-1000; their recipes
remain available for development. Coleco and Atari ST installations need
their matching Direct/Scanlines video parts; firmware remains user-supplied.
Their package builds and timing results no longer gate the default OS image.
`fes.pcxt-dos` is the sole installable PC/XT package, built with Quartus. Its producer gates reported
internal timing and repeat RBF identity; physical interface/reset and hardware
acceptance remain separate. Nextpnr is advisory under issue archive DeanoC/fes#840.
For a deliberately expanded image selection, optional-core omission still uses
`unavailable-cores.json`; `FES_REQUIRE_ALL_CORES=1` requires every selected core.
See [core status](core-status.md) for package evidence.

Package IDs and payload digests are recorded in generated per-core selection
files, including `fes-sms.package-selection.toml`,
`fes-sg1000.package-selection.toml` and `fes-spectrum.package-selection.toml`.
A successful package-only C64 preparation would use
`fes-c64.package-selection.toml`.
The selected FPGA sources are the tracked
`sources/misteross` module at the selected FES commit. Each registered
producer selects the per-core lock in its `config/core-recipes.toml` entry.
The locks currently contain the same Mistral commit and the same Yosys
`a4f4f071` (one pin, gcc-14/g++-14). Use the matching
`make toolchain-fes-<core>` target when provisioning a selected core. Inspect
`config/core-recipes.toml` for each registered producer's current lock and HIP
settings. Freeze-scaffold
compose is documented in [FPGA cartridge expansion](fpga-expansion.md).
An older sealed SMS package does not accept a bitstream built from a later
tree. See [FES ZX81](fes-zx81.md) for the ZX81 machine contract.

The default `native-integration-dev` profile installs the locked idle RBF and
`fes.menu`. Playable cores are separate installations.

The FES image route is package-only. The accepted product policy allows a
labelled `quartus` variant alongside an `oss` (HIP/nextpnr) build; see
[Quartus-built cores](design/quartus-cores.md). The recipe registry selects
exactly one producer per core and board: on DE10, Quartus Lite for the ZX81
family, `fes.pcxt-dos`, `fes.pc286` and `fes.pc386`, and OSS for every other core; on DE25,
Quartus Pro 26.3 for its registered recipes. It does not yet choose between OSS
and Quartus variants of one core, and other Quartus recipes are bring-up or
oracle checks. There is no `FES_OSS_ONLY` control in this tree. Each package can be
installed on the host and given an explicit library entry; the package route
does not infer ROM or media inputs or replace the existing catalog system.

## ROM linking transition

Format 4 adds two ordered, required ROM sources to the existing download-time
linker. The development Coleco MegaCart shell uses the title's named `coleco-bios`
selection for an exact 8,192-byte BIOS and its named `coleco-cart` selection
for an exact 131,072-byte cartridge. The source-only `rom-link-v2.json`
archive carries both original objects and an optional exact-shell SGM archive;
the target verifies each digest, composes the expansion and patches the sealed
139,264-byte ROM map before programming. Status exposes both source identities
in `rom_links`. Format-3 `rom_link` keeps its one-source behavior. The factory
Coleco package is also format 4, with an exact 8,192-byte `coleco-bios` at
source offset 0 and a 16,384-byte `coleco-cart` at offset 8,192. It does not
keep blob, stream, or firmware mailboxes. The separate development MegaCart
producer is imported explicitly because `config/core-recipes.toml` selects one
producer per core ID and board.

Recipe lookup defaults to `de10-nano`. Explicit `de25-nano` lookup selects
the registered Quartus Pro 26.3 producers (`fes.menu`, `fes.zx81`,
`fes.spectrum`, `fes.atari-st`, `fes.c64`, `fes.pcxt-dos`); an absent DE25
core is refused.
Core IDs, selection filenames and package environment names are unique within
each board. Cached package inspection also checks the independently selected
board against the package target. The shared resolver authenticates the DE25
producer's source, installed tools and execution settings before looking for
an eligible package. This adds board selection, while general same-board
dual-toolchain selection and `FES_OSS_ONLY` remain unimplemented. See the
[executed board-selection record](validation/2026-11-02-de25-board-recipes/README.md).

Format-3 packages seal one named ROM requirement and its CRAM map alongside the
base RBF. Select an exact-size binary for the title using the
[ROM selection API](../sources/FogCast/docs/core-package-library.md).
The host sends source inputs; the target agent's Go linker composes any selected
expansion and merges the ROM before the runtime downloads the resulting RBF.
This path needs no Python on the kit and requires runtime capability
`rom_linking: 1`. Status records the map, source ROM and programmed RBF digests;
restart adoption independently reconstructs the retained programmed bytes.

The ZX81, SMS, SG-1000, Apple II, Commodore 64, ZX Spectrum 48K and Atari ST
producers export format 3 when sealed. The factory Coleco and development
MegaCart producers export format 4.
Other core producers retain format 2 and their current media/firmware paths
until explicitly converted. SMS requires an exact 32 KiB `cartridge-rom`;
SG-1000 requires an exact 16 KiB `cartridge-rom`; factory Coleco requires an
exact 8 KiB `coleco-bios` and 16 KiB `coleco-cart`. Pad a shorter fixed-map
cartridge with `0xff` before import. Apple II requires an exact 16 KiB
`apple2-firmware` image covering `$C000–$FFFF`; its slot cards and floppy
media are separate inputs (see the
[core README](../sources/misteross/cores/fes-apple2/README.md)).
All C64 and C64C models on DE10 and DE25 use one 36 KiB `c64-firmware`
image with 8 KiB BASIC, 8 KiB KERNAL, 4 KiB character ROM and 16 KiB 1541
ROM in that order. [FES Open C64](../sources/misteross/firmware/c64/README.md)
builds that input from free sources. The disk interface is `fes.media.c64-disk` 1.0, an exact
174,848-byte `.d64` on media unit 0. Only `fes.media.c64-disk-write`
allows guest writes and persistent snapshots. `fes.media.c64-tape` adds
TAP v0/v1 playback on unit 1. Both extensions require `fes.computer` 1.1.
The two cartridge sockets are
the optional `fes.expansion.c64-bus` 1.0.
`fes.spectrum` is the 48K, the 128K/+2, the +2A/+3 and the Pentagon 128 in one
package. Its Model setting (`fes.machine.model`) chooses the machine at launch.
The package requires one 160 KiB `spectrum-firmware`: the 16 KiB 48K ROM, the
32 KiB 128K ROMs (editor, then 48 BASIC), the 64 KiB +3 ROMs (0–3 in order) and
the 48 KiB Pentagon ROMs (128, 48 BASIC, then TR-DOS). FogCast also takes any one
of those files on its own and puts it in its place in the image. A model whose
ROM is not there does not launch. Edge cards, tapes (`.tzx`, `.tap`, `.pzx` or
`.csw`) and disks are separate inputs; a `.dsk` makes the title a +3, a `.trd`
or `.scl` a Pentagon, and a snapshot picks a model that can run it (see the
[core README](https://github.com/fes-system/fes-spectrum/blob/main/cores/fes-spectrum/README.md)).
`fes.c64` is the C64 and C64C in one package. Its Model setting chooses PAL, NTSC,
early NTSC or PAL-N timing and the 6581 or 8580 SID. Every model takes the same
36 KiB `c64-firmware`. A title of the one-model packages it replaces
(`fes.c64-ntsc`, `fes.c64-early-ntsc`, `fes.c64-pal-n`, `fes.c64c` and
`fes.c64c-ntsc`) moves to it at its next launch, with the same model, ROM and disk.

Installed one-model packages (`fes.spectrum` before 1.0.0, `fes.spectrum128`,
`fes.spectrum-plus3` and `fes.pentagon`) keep working with their own firmware
(16 KiB `spectrum-firmware`, 32 KiB `spectrum128-firmware`, 64 KiB
`spectrum-plus3-firmware`, 48 KiB `pentagon-firmware`). When a `fes.spectrum`
package with the model setting is installed for the same kit, a title of one of
them moves to it at its next launch, with the same model, ROM, media and saves.
A title with an expansion fitted stays where it is.
`fes.zx81` is the ZX81, ZX80, TS1000 and TS1500 in one package. Its Model and
Memory settings (`fes.machine.model`) choose the machine at launch. The DE10
package requires a 12288-byte `machine-rom`: the 8 KiB ZX81 or Timex ROM, then
the 4 KiB ZX80 ROM. FogCast also takes either ROM file on its own and puts it in
its place in the image. The tape unit takes `.p` programs and ZX80 `.o` programs;
choosing a `.o` tape makes the title a ZX80, and a `.p` tape makes a ZX80 title a
ZX81 again.
Installed packages of the four earlier cores, one per model, keep working:
`fes.zx80` takes a 4096-byte `zx80-rom` and `.o` tapes only, `fes.ts1000` and
`fes.ts1500` an 8192-byte `ts1000-firmware` or `ts1500-firmware`. When a
`fes.zx81` package with the model setting is installed for the same kit, a title
of one of them moves to it at its next launch, with the same model, ROM, tape and
saves. A title with an expansion fitted stays where it is.
The tape size limit on the DE25 (`protocol.Zx81TapeMaxBytesFor`) and the `.o`
rule of `fes.zx80` key on core id, because `fes.media.zx81-tape` 1.0 carries
neither.
Hardware evidence is tied to the exact tested package and software; rebuilding
a package does not inherit earlier acceptance. Cartridge ROM packages must remove redundant reset-held application
blob/stream mailboxes; firmware ROM packages may retain separate tape/disk input.

## Durable target installation

The [durable kit core library](kit-core-library.md) installs and selects immutable
versions on an existing FESDATA3 volume through the target REST API. It retains
the factory inventory and older versions, and changes the selected package in
the kit inventory without an OS rebuild, reboot or service restart. Host library
entries name their own package IDs; installation does not activate the FPGA.

## Library video preference

Settings selects the household `direct` or `scanlines` preference for the next
launch. Manage FPGA Library imports a video archive with its profile. The CLI
equivalents are `fogcast video-profile scanlines`,
`fogcast video-part-install scanlines /absolute/path/part.tar`, and
`fogcast core-video GAME_ID` to inspect the resolved choice.

The factory Coleco recipe emits a format-4 native-pixel video shell. Its
256×192 indexed source feeds a linked part that owns frame capture and 720p
output. The earlier raster video shell remains supported with its own
slot/map/layout. A part binds to one exact package and its frozen socket.
Import and launch run the real FPGA
linker. Play combines the video part with the title's selected CPU expansion;
the target independently recomposes the transport and admits its library data
namespace before programming. Existing cartridge/firmware delivery follows
the activated package generation.

If Scanlines has no installed matching part, Play selects a valid matching
Direct part and the library panel explains why. Native shells have no built-in
output: a missing selected Direct part blocks launch before target calls.
A valid selected Scanlines part does not require Direct to be installed.
Older raster shells retain their built-in Direct fallback. An installed selected part that
fails integrity or compatibility checks rejects the launch before hardware
mutation. Missing parts do not prove insufficient FPGA capacity. A rebuilt
shell needs its own sealed parts. The factory recipe builds matching Direct and
Scanlines archives and retains them separately from the canonical core package.
Settings do not alter a running session. ROM-linked format-3/4
parts, other video standards, CRT/DDR/overlay processors and audio parts are
not supported by this initial library path.

## Build and inspect

For a single core without image assembly, use the
[core developer workflow](core-development.md). Producer descriptors live in
`config/core-recipes.toml`; package capabilities remain in sealed manifests.

FES resolves every selected package from its misteross recipe before an image
or development-cache reuse decision. It authenticates the clean misteross
source, the pinned OSS tools and each canonical build-input record. A cached
package is reused only when its matching build-input bytes, manifest, payload,
build identity and provenance all validate. A miss runs that recipe once and
the result goes through the same checks.

The FES package producers use the authenticated HIP/nextpnr route, except
where a core's registered row selects Quartus: `fes.zx81` and PC/XT. A miss for one of those
runs its Quartus Lite producer, authenticated against the core's
`quartus.lock` through `QUARTUS_ROOTDIR`; the ZX81's nextpnr build is
advisory and is never selected for a package or image.
Functional builds also require `/usr/bin/strace` with `--kill-on-exit` support
for compiler input checks. The tracer and its libraries are fingerprinted;
changing them changes the execution identity. Non-executable Markdown remains
documentation: using it as a compiler or ordinary Python helper input rejects
the build instead of sealing a package with an incomplete identity.
The parent default path opts all selected FES package producers into the
shared compiler cache at the primary FES checkout's
`out/cache/misteross-toolchains`, or under the configured `FES_CACHE_ROOT`.
Shared mode verifies the selected misteross checkout and lock pins, then
authenticates Yosys, nextpnr-mistral and Mistral from the published cache
installs the lock's pins select rather than from `build/toolchain` in that
checkout. An old package record still cannot prove which tools are selected
now. A new checkout can prepare and check the shared installs with:

```sh
make dev
# If this reports missing authenticated FES package build inputs, provision
# the selected registered core with its matching toolchain-fes-<core> target.
work="$PWD/sources/misteross"
cache=$(python3 -c 'import sys; sys.path.insert(0, "scripts"); from recipes import TOOLCHAIN_CACHE_ROOT; print(TOOLCHAIN_CACHE_ROOT)')
FES_TOOLCHAIN_CACHE_ROOT="$cache" \
  make -C "$work" toolchain-fes
FES_TOOLCHAIN_CACHE_ROOT="$cache" \
  FES_TOOLCHAIN_GPU_ROUTER=HIP \
  FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' \
  make -C "$work" doctor-strict
# A ZX81-family package is built by Quartus Lite: set QUARTUS_ROOTDIR to the
# install cores/fes-zx81/quartus.lock pins. Its ROM map reads the pinned
# Mistral database, which this target places in the shared cache:
FES_TOOLCHAIN_CACHE_ROOT="$cache" \
  make -C "$work" toolchain-fes-zx81
# Seed the Coleco slot when Coleco packages are selected:
FES_TOOLCHAIN_CACHE_ROOT="$cache" \
  make -C "$work" toolchain-fes-coleco
FES_TOOLCHAIN_CACHE_ROOT="$cache" \
  FES_TOOLCHAIN_LOCKFILE=cores/fes-coleco/toolchain.lock \
  FES_TOOLCHAIN_GPU_ROUTER=HIP \
  FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' \
  make -C "$work" doctor-strict
make dev
```

`FES_TOOLCHAIN_CACHE_ROOT` selects the parent shared-cache root; `CACHE_ROOT`
is not a substitute for it. The generic `toolchain-fes` target selects the
repository-level lock; registered package builds use their corresponding
`toolchain-fes-<core>` target. The image build authenticates every selected
core against the installs its own lock pins, and its error names the lock
whose install is missing. The cache holds one install per tool and commit, so after a core's
lock moves, provision that core's target to build the newly pinned tool. The
Coleco example above compiles the authenticated HIP nextpnr its lock pins; the
ZX81 example provisions only the Mistral database its Quartus producer reads. `make toolchain` may compile the pinned tools into the shared
installs and is intentionally separate from ordinary parent tests.
`make host` remains independent of package and FPGA tool authentication.
CUDA nextpnr installs (`FES_TOOLCHAIN_GPU_ROUTER=CUDA`) also key on
`FES_TOOLCHAIN_CUDA_ARCHITECTURES` (default `86`, native sm_86 code that needs
no PTX JIT); see `sources/misteross/docs/architecture.md`.
`make check` validates
the shared ABI and programming definitions, their three real generated
consumers, and all shared fixture copies without running synthesis.

The parent publishes and receipts these external image inputs:

```text
fes-menu.package-selection.toml
fes-pong.package-selection.toml
fes-zx81.package-selection.toml
fes-coleco.package-selection.toml
fes-sms.package-selection.toml
fes-sg1000.package-selection.toml
fes-spectrum.package-selection.toml
fes-ramtest.package-selection.toml
core-packages/<package-id>/manifest.toml
core-packages/<package-id>/core.rbf
core-packages/<package-id>/rom-map.json  # formats 3 and 4
fes-core-video-parts.json                # selected video inventory
core-video-parts/index.json
core-video-parts/<shell-package-id>/<part-id>.tar
```

The installed directory is
`/usr/share/mister-runtime/core-packages/<package-id>/`. The child image builder
revalidates the package during fetch, install and image verification and records
the selection in its installed build inputs. Two-pass cold builds compare the
selection from both independent passes. Development and cold receipts include the exact
selection, manifest, payload and optional ROM-map hashes; a metadata-only manifest change
invalidates image reuse even when the RBF bytes do not change.

Menu (`fes.menu`) is an image service package, not a playable library core. The native
image installs its sealed selection at
`/usr/share/mister-runtime/selections/fes-menu.package.toml`. Runtime startup
uses that exact package and the kit UI enables native HDMI presentation. The
boot splash remains the fallback if menu activation fails.

On a host with a running `fogcast-api`, inspect and explicitly load a package:

```sh
out/native-integration-dev/fogcast core-inspect /absolute/path/core.fcore
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 \
  core-load /absolute/path/core.fcore
out/native-integration-dev/fogcast status
out/native-integration-dev/fogcast stop
```

`core-inspect` is local and read-only. `core-load` uses the running host-owned
session; its API origin precedence is `--api`, `FOGCAST_API`, then
`http://127.0.0.1:8787`. A successful load retains the package, reports its
declared and observed identities and assigns a generation. `stop` retires input,
returns the runtime to idle and releases the session. A package admission error
does not fall back to interpreting the input as a raw RBF.

Existing raw development-RBF loading remains available through its existing
MiSTer-compatible development route. It retains the earlier conservative
behavior: no inferred game/media launch and no fabricated custom ABI or input
capability. The separate `development-contained-v1` profile is an explicit raw
diagnostic selection with contained bridges and SDRAM. Its live identity is
unverified, so it infers no ABI and exposes no controller or video service.
The package-only image does not use catalog bundle inputs or legacy runtime
system-selection variables; it installs only the selected sealed packages.

## Install and select a library package

For a single sealed package on an already-compatible platform, the
[package-only acceptance runner](package-acceptance.md) automates explicit host
import, compatibility, selection and launch/Stop without rebuilding the image.
The image's closed package set is not the host library's admission allowlist.

The producer writes an installable archive at
`out/work/misteross-<selected-revision>/build/packages/<package-id>.fcore`.
Use the package ID in `fes-pong.package-selection.toml` to select the matching
archive; the ZX81 and Coleco records follow the same per-core naming pattern.
The image directory and the host archive store have separate roles:
installation on the host retains the archive used for future library launches.

With the running host API:

```sh
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-install /absolute/path/core.fcore
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-list
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-check PACKAGE_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-entry 'Standalone FES Pong' PACKAGE_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-entry 'ZX81' PACKAGE_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 core-select GAME_ID CURRENT_PACKAGE_ID NEXT_PACKAGE_ID
```

The selected packages are image inputs as well as host library packages. Host
`core-install` / `core-entry` plus `POST /api/v1/session/launch` with the
returned `game_id` is the library path. The ZX81 package remains a volatile
`fes.simple-computer` package (`fes.keyboard`, no gamepad), and `core-load`
remains development-only without creating a library entry.

Import works offline and never activates hardware. Creating an entry or changing
its selected version requires current target compatibility. Selection is an
explicit checked update for the next launch; the currently running package keeps
its actual identity. Select a retained older package to roll back. Neither
import nor selection rebuilds compilers or FPGA payloads.

### Library media

Multiple titles can use one core/package; only duplicate core/title pairs
conflict. Library entries
select immutable media by SHA-256, independently of the installed package:

```sh
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-media-install /absolute/path/controller.rom
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-media-capabilities PACKAGE_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-entry 'Coleco controls' PACKAGE_ID blob MEDIA_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID none MEDIA_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID OLD_MEDIA_ID NEW_MEDIA_ID
out/native-integration-dev/fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID OLD_MEDIA_ID none
```

Use the returned `media_id` and `game_id`; the create and select examples are
alternative workflows. `none` is the CLI spelling for an empty selection.
Selection checks both the expected package and media IDs and affects the next
launch. Changing the original file does not change imported bytes; import the
new bytes and explicitly select their new digest. Package changes retain media.

Host storage accepts 1 byte through 32 MiB in bounded-memory streams and 64 KiB catalog
chunks. That limit is separate from the selected core's media capacity.
`core-media-capabilities` reports the offline supported declaration, including
role, format, minimum/maximum size and transport, with target compatibility
explicitly unknown. Unknown interface versions do not inherit larger capacity.

The legacy `fes.media.blob` 1.0 target transport accepts 1 through 16,384 bytes
(16 KiB), with either `fes.simple-computer` 1.0 or `fes.application` 1.0.
That limit is unchanged. The
implemented `fes.media.blob-stream` 1.0 transport is a distinct interface, not
a widening of legacy blob 1.0. Stream-enabled SMS supports 1 through 32,768
bytes (32 KiB) on its fixed `0x0000–0x7fff` map. The selected Coleco application
package also supports streamed media up to 32 KiB, mapped at `0x8000–0xffff`.
Coleco images of at most 16 KiB retain the existing mirroring; larger images
return `0xff` beyond the committed length. Both transports use the library
media role `blob`; the role alone does not identify the transport or capacity.
Stream delivery requires verified active stream support and checks the endpoint's
observed capacity separately from the offline declaration and host storage limit.
Neither transport implies arbitrary cartridge or mapper support.

New Coleco entries require explicit media to run a diagnostic;
package-only entries upload nothing. Schema 7 migrates existing Coleco entries
once to the historical diagnostic as ordinary selected media. Clearing that
selection is preserved across restart.

For example, importing a 512 KiB ROM succeeds, but selecting it for blob 1.0
fails before hardware activation and leaves the previous selection unchanged.
See [media capacity and transport](core-media-evolution.md) for the current
storage boundary and implemented versioned stream path. A kit result for an
older sealed package does not accept a later bitstream; those notes are under
[validation/](validation/).

Media bytes and selections live in the host catalog, so back it up alongside
the package store. Where a core supports persistence, settings/progress remain
core-scoped: different titles using that core do not gain separate save slots.
The raw `core-media` development upload remains available, and the parent
target-acceptance runner's `--media` option exercises that diagnostic path,
not selected-media acceptance.

The host retains all versions under `~/.local/share/fogcast/core-packages/`;
back up that directory together with its catalog database. Appliance image
recovery remains independent of these host files. See the selected
[FogCast operator/API guide](../sources/FogCast/docs/core-package-library.md)
for response contracts, persistence and recovery behavior.

## Package and ABI compatibility

`mister-packages` owns the format-2/3/4 schemas, FES GP ABI and DE10-Nano programming
profiles. `misteross` owns package construction and build provenance. The
package ID hashes the exact manifest and payload bytes, plus the sealed ROM map
for formats 3 and 4, so changing any member creates a different immutable identity.
Package `version` follows semantic
version syntax and describes the packaged core release; it does not relax ABI
checks.

Inspection accepts an unknown but well-formed ABI so tools can describe it.
Loading requires a runtime-advertised programming profile and ABI major, the
declared required interfaces, and profile-specific observed identity. Minor
versions and optional interfaces are negotiated from the runtime registry.
FogCast consumes that advertised registry generically; it does not carry a
second generated Go allowlist. The runtime C++ and misteross Verilog consumers
are regenerated from the shared FES GP definition.

Installed packages can appear under **FPGA cores** in the ordinary library.
The existing session launch, controller input and Stop paths handle these entries. Parent tests and component tests cover package admission, lifecycle,
input retirement, fixed HDMI setup and image placement. Physical acceptance of
the newly assembled image remains a separate exact-artifact kit operation.

## Component entrypoints

| Concern | Entry point |
| --- | --- |
| Shared schema, ABI and profiles | `sources/mister-packages/packages/` and `cmd/mister-packages` |
| FPGA recipe and package export | `sources/misteross/scripts/build_fes_pong.py` and `scripts/export_core_package.py` |
| Hardware admission and lifecycle | `sources/libmister-runtime/src/native/` and the runtime daemon protocol |
| Host session, transfer and CLI | `sources/FogCast/corepackage`, `sources/FogCast/hostclient`, `internal/misterruntime`, and `internal/fogcastcli` |
| Selection, receipts and assembly | `scripts/bundle.py`, `scripts/build.py`, and `scripts/native_dev.py` |

## Integration evidence

See [core package library validation](validation/2026-09-09-core-package-library.md)
for selected revisions, software checks and the distinction between diagnostic
and exact-image hardware acceptance.

## Operator publication

`config/core-library.toml` selects first-party catalog entries and curates their
labels, systems and standing from the registered recipes. `make core-catalog`
publishes only supplied verified core-dev receipts;
metadata alone cannot make a core installable. Its version-1 `catalog.json`
contains a stable source namespace and a SHA-256 of the compact sorted-key UTF-8
JSON body excluding `catalog_sha256`. Artifacts carry separate canonical package
and archive identities. Unproduced rows deliberately omit artifact fields.

FogCast optionally reads this local publication for browser installation and
manifest-derived guided ROM setup. See its `docs/core-package-library.md` for
configuration. The factory image's package set is independent of this catalog.
Publication bundles no private ROMs and performs no compiler or kit operation.

Preparing `fes.coleco` also freezes its selected Direct/Scanlines inventory and
archives into the source-bound receipt. `core-catalog` publishes those companions
with the shell, and the existing browser Install action validates all selected
archives before importing the package and video mappings. Reinstallation is
idempotent; a conflicting existing mapping requires explicit repair. Manual
`core-install` imports only its `.fcore`; use the catalog publication to install
the factory video choices together.
