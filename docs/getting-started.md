# Getting started with FES

Start at FES when you want to build a known combination of FogCast, the native
runtime and FPGA artifacts. Create a FES task worktree when you want to change
one or several of those modules. The [project map](project-map.md) explains the
distinction. Which cores exist, and what ABI they declare, is
[core status](core-status.md).

FES is a two-board platform. **DE25-Nano** is the primary board. Bare-metal
FesOS is the intended primary DE25 OS
([ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)); DE25 Linux is the
backup path. **DE10-Nano** remains supported. The parent `make` default is
still the DE10 `native-integration-dev` package-only image. That default is a
build convenience, not a statement that DE10 is the only product board.

## 1. Prepare the checkout

Parent builds currently run on Linux amd64. Install Git, GNU Make, Python 3.11+
and Go; image builds also require a running Docker-compatible container engine.
Go selects the version required by the chosen FogCast `go.mod` (currently
1.26.5). The default DE10-Nano bootstrap image uses authenticated HIP/nextpnr
producers (`fes.menu`), so Quartus is not required for that package-only image.
Registered playable recipes select Quartus Lite 17.0.2 for the DE10 ZX81
family, PC/XT (`fes.pcxt-dos`) and `fes.pc386`, and Quartus Pro 26.3 for
DE25-Nano recipes. General same-board dual-variant selection and `FES_OSS_ONLY`
remain pending ([Quartus-built cores](design/quartus-cores.md)).

The live repository is [fes-system/fes](https://github.com/fes-system/fes).
First-party modules are tracked in this tree.

```sh
git clone git@github.com:fes-system/fes.git
cd fes
git status
make check
```

Original URLs, commits and trees of the imported modules are recorded in
[config/source-imports.toml](../config/source-imports.toml).

`make check` validates committed module sources, FES artifact policy and
generated consumers. It needs Go but does not build an image or use the kit.
For everyday software iteration, use the [affected tests](test-changed.md):

```sh
python3 scripts/test_changed.py --base origin/main --plan-only
python3 scripts/test_changed.py --base origin/main
make check-generated
```

`make generate` refreshes mapped definitions and fixtures after authoritative
inputs change; review those edits together with their consumers. The full
`make test` suite additionally covers platform and image-recipe tests and
provisions its pinned platform/media containers. Docker must be available, with
network access for the first provisioning. For host compilation, use `make host`;
Docker is not required for that path. `make doctor` also checks the container
engine, and does not check Quartus availability. Build commands consume
committed snapshots; local module tests can exercise uncommitted work.

## 2. Choose what to build

To run a new or changed core on a kit you need none of the image or media rows
below. Load its package over the network: [Run a core on a kit](run-a-core.md).

| Your task | Command | Outputs |
| --- | --- | --- |
| Check Linux/Go/container prerequisites | `make doctor` | Prerequisite and selected-revision report |
| Build the host CLI and browser API | `make host` | `out/native-integration-dev/fogcast` and `fogcast-api` |
| Build an everyday DE10 diagnostic target image | `make dev` | `out/native-integration-dev/development/linux.img` |
| Build a DE25 Linux diagnostic image | `make dev BOARD=de25-nano DE25_IMAGE=/absolute/managed-base IMAGE_KERNEL=/absolute/kernel IMAGE_SDK=/absolute/owner-sdk.tar.gz` | `out/de25-nano/development/` ([requirements](development.md#de25-source-development)) |
| Build the DE25 FesOS launcher SD image | `FES_EXPERIMENTAL_DE25_EMBEDDED=1 make de25-embedded-image` | `out/de25-nano-embedded` ([launcher guide](../platform/embedded/nano/launcher.md#3-build-and-verify-the-sd-image)) |
| Build the Zero-QSPI Linux + FesOS dual-boot card | `FES_EXPERIMENTAL_DE25_EMBEDDED=1 make de25-dualboot-image` | `out/de25-nano-dualboot` ([dual-boot](de25-dualboot.md)) |
| Assemble a clean one-pass OS from [prebuilt inputs](image-artifacts.md) | `make image IMAGE_ARTIFACTS=/absolute/artifacts` | `out/native-integration-dev/linux.img` and image evidence |
| Build a stabilized host/image combination | `make build` | Host binaries and clean one-pass image under `out/native-integration-dev/` |
| Verify that clean combination | `make verify` | Receipt checks, structural checks and QEMU packaging smoke |
| Publish flashable native media | `make media` | `out/native-integration-dev/media/current/fes.img` and receipts |
| Reverify published native media | `make verify-media` | Media, payload, embedded-rootfs and QEMU checks |

FesOS image builds still require `FES_EXPERIMENTAL_DE25_EMBEDDED=1`. That flag
is a remaining Makefile interlock in `platform/embedded/experiment.py`, not a
statement that FesOS is a side experiment. `make verify-de25-embedded-image`
and `make verify-de25-dualboot-image` check those cards with the same inputs.

For the default package-only image, the first producer run authenticates or
reuses the selected HIP/nextpnr toolchain automatically. A package runs its
core's registered producer: Quartus Lite for the DE10 ZX81 family, PC/XT
(`fes.pcxt-dos`) and `fes.pc386` ([Quartus-built cores](design/quartus-cores.md)),
Quartus Pro 26.3 for DE25 recipes, and HIP/nextpnr otherwise.
Other Quartus recipes are oracle checks. The integrated path does not yet
choose between OSS and Quartus variants of one core. Quartus is never an
automatic fallback and never creates a legacy image bundle.

The first development build can copy a compatible existing clean base or build
it once. Later builds retain unchanged compiler/base packages. Completely
unchanged outputs are reused after hash checks. See
[incremental native builds](development.md#incremental-native-image) for cache
invalidation and output details. Compiler and functional-package caches default
to the primary FES checkout's `out/cache`, shared across its worktrees; an
absolute `FES_CACHE_ROOT` selects another stable location. Do not relocate
authenticated compiler installations by copying their directories. `make dev`
builds the target image only; run `make host` separately when you need host
binaries.

DE25 Linux uses the same source workflow with an explicit managed AArch64
SDK/base and matching owner kernel/compiler. MENU must first be admitted
through its Quartus recipe. Missing MENU is refused before target software or
OS compilation. See [DE25 source development](development.md#de25-source-development).

For clean DE10 integration verification:

```sh
make build
make verify
make media
make verify-media
```

`make build` also reuses matching complete outputs. When it must assemble a new
image, it runs one clean pass by default. Set `IMAGE_PASSES=2` for build and
verify to compare two independent passes. `make rebuild` forces the host,
selected package production and the selected number of image passes; use it
when that expensive work is intended. The default parent profile is
`native-integration-dev`. DE25-Nano Linux is selected explicitly with
`BOARD=de25-nano`.

`make verify` requires both host and clean-image receipts, so run `make host`
as well if you previously built only `make image`. The host receipt names
linux/amd64; a Darwin sofa binary is a separate FogCast-native product.

`make media` expects the private host FogCast configuration described in step 3
so it can embed the selected target agent automatically. Set up that file before
publishing media, or set `FES_UNPROVISIONED=1` when an image without an agent
configuration is deliberately required.

`make dev` supports the current integration profile and its package-only image
contract.

## 3. Run the host

Host compilation does not configure your game library or target. Keep an
existing working configuration if you have one. For a new setup, save this as
a private file such as `~/.config/fogcast/config.toml` with mode `0600`:

```toml
selected_target = "local"
request_timeout_seconds = 12
upload_timeout_seconds = 60

[[targets]]
name = "local"
enabled = false
```

This minimal configuration is accepted by the selected FogCast loader. It has
no game-library roots and no enabled hardware target. Host `[mesh] ensure`
and `[mesh] placement` both default to false, so this file enables neither.
The kit runs its own host and uses its local agent. See
[mesh under kit-as-host](mesh-kit-host.md) for the current topology and
remote-source design.

To add a mounted library, append a table using an existing absolute directory:

```toml
[[libraries]]
id = "megadrive-main"
system = "megadrive"
root = "/absolute/path/to/your/megadrive-games"
```

To have the host select the firmware FES may ship (the Spectrum ROMs and
EmuTOS), stage it with `python3 scripts/bundled_firmware.py --output DIR` and
add `[firmware]` with `bundled_dir = "DIR"` ([bundled firmware](bundled-firmware.md)).
[ADR 0014](adr/0014-firmware-from-the-catalog.md) moves free firmware and disks
onto catalog entries; kit software still stages the current bundled set until
every channel can read those entries.

To connect a configured target, change the target table to `enabled = true` and
supply both `address = "http://YOUR_TARGET:8182"` and
`agent = "YOUR_TARGET_AGENT_TOKEN"`. Replace those placeholders with the actual
settings. The `agent` field is the API credential, not the target's SSH password.
Follow the component's [development guide](../sources/FogCast/docs/DEVELOPMENT.md)
for the designated kit and its existing setup. The
[configuration loader](../sources/FogCast/fogcast/config.go) is authoritative for
accepted fields. Keep local paths and credentials out of the parent repository.

With your configuration available:

```sh
out/native-integration-dev/fogcast --help
out/native-integration-dev/fogcast-api --config /absolute/path/config.toml --listen 127.0.0.1:8787
```

Open `http://127.0.0.1:8787` in your browser. The server stays in the foreground;
stop it with Ctrl-C. If another host instance uses that port, choose a different
port rather than stopping an existing session. Tenfoot on the kit is the sole
interactive UI ([ADR 0003](adr/0003-tenfoot-sole-interactive-ui.md)).

Restart the host after editing its configuration file. After configuring a
library, scan it from another terminal at the FES root:

```sh
out/native-integration-dev/fogcast --config /absolute/path/config.toml scan
out/native-integration-dev/fogcast --config /absolute/path/config.toml games
```

These commands update/read the host's local library index. The SDL tenfoot
launcher has its
own [component build guide](../sources/FogCast/docs/native-tenfoot-launcher/README.md).

## 4. Build bootable media

Only a new kit, or a kit whose card no longer boots, needs a card.
[Running a core](run-a-core.md) does not.

On the default DE10 profile, `linux.img` is an ARMv7 root filesystem, not a
flashable SD-card image. After a successful cold `make build` and `make verify`,
run `make media` to publish the flashable raw disk image at
`out/native-integration-dev/media/current/fes.img`.
When the private host configuration exists, this command automatically embeds
the target agent file, so the card can be inserted and booted without creating
files by hand. `make verify-media` rechecks the media without writing a block
device. The default host file is `~/.config/fogcast/config.toml`; override it
with `FES_HOST_CONFIG=/absolute/path/config.toml`.

```sh
make media
```

The generated target config contains only the token and fixed MiSTer paths; its
contents are never logged or committed. Use `make media FES_UNPROVISIONED=1`
only when an unprovisioned image is intentional (CI sets `CI=true` automatically
to prevent host credentials from being picked up). Read [bootable media](bootable-media.md)
for explicit custom configurations, immutable generation rollback and the
separately authorized physical-card acceptance procedure.

DE25 FesOS and dual-boot cards use the image targets in step 2, not `make media`.

## 5. Understand the target output

On the default DE10 profile, `linux.img` is an ARMv7 root filesystem for the
MiSTer target, not a complete bootable SD-card image. The default contains the
native runtime, locked idle RBF and `fes.menu` display firmware from
[the default profile](../profiles/native-integration-dev.toml).
Install playable systems such as `fes.pong`, `fes.zx81` and `fes.coleco`
separately through the core catalog. Their builds do not block OS work.
Use the media command above for the complete flashable layout. The image has
no legacy bundle lane. The build, dev, verify and media paths use the
same closed package set containing MENU only.

DE25 Linux images are AArch64. DE25 FesOS images are the native Tenfoot SD
cards described above. Playable cores still install from the catalog on both
boards. MiSTer ports pinned in [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml) run on
the DE25 MiSTer shell.

Build commands do not deploy. Use the exact kit and deployment instructions in
the selected FogCast [working policy](../sources/FogCast/AGENTS.md) and
[development guide](../sources/FogCast/docs/DEVELOPMENT.md). A development image
is suitable for bounded diagnostics. QEMU checks packaging; actual FPGA, video
and input behavior require separate hardware checks of the exact image.

## If a check fails

| Message or symptom | Next step |
| --- | --- |
| First-party modules are absent | Check that this checkout is a complete `fes-system/fes` clone |
| `source checkout is dirty` | Run focused tests during iteration, then commit the reviewed module changes before a selected-source build |
| Generated consumer or copied source-pin drift | Update the authoritative definition, run `make generate`, review all consumer edits, then `make check-generated` |
| Generated runtime lock is stale | Regenerate through the FES build path; artifact policy belongs to `image/build/native-inputs.toml` |
| Private GitHub pin fetch failed / requires `GITHUB_TOKEN` | Splash/idle are in-tree and do not need a misteross token. For other private GitHub pins, export `GITHUB_TOKEN` or `GH_TOKEN` with `contents:read`, then retry. |
| Missing Quartus | DE10 `fes.zx81`, PC/XT (`fes.pcxt-dos`) and `fes.pc386` packages need Quartus Lite 17.0.2; DE25 packages need Quartus Pro 26.3. Set `QUARTUS_ROOTDIR` to the install the core's `quartus.lock` pins (the DE10 ZX81 also needs `make -C sources/misteross toolchain-fes-zx81` for its ROM database) and run under the [Quartus lease](design/quartus-hosts.md). Other DE10 packages use HIP/nextpnr, and their Quartus recipes are documented oracle checks. |
| FesOS image refused | Set `FES_EXPERIMENTAL_DE25_EMBEDDED=1`. The Makefile targets call `platform/embedded/experiment.py`, which refuses any other value. |
| Build already running | Coordinate with its operator; one parent build owns this checkout at a time |
| Verify reports stale outputs | Run the matching `make build`; a development receipt cannot replace a clean image receipt |

Next: [change a component](development.md#isolate-component-work) or
[assign a bounded agent task](agent-workflow.md).

## Image pass policy

`make image IMAGE_ARTIFACTS=/absolute/artifacts` uses one pass by default, including
CI. Image hashes, structure and QEMU packaging are still checked. `make release
RELEASE_VERSION=dev.1` preserves the requested version and records the actual pass
count in `evidence.json`; single-pass releases support normal bootstrap and media
assembly. Their verification reports reproducibility as `not-run-single-pass`.

For two independent OS builds and a byte-for-byte comparison, use
`IMAGE_PASSES=2` consistently with `make image`, `make verify`, and `make release`.
A cached one-pass image cannot satisfy that request. See [image assembly](image-assembly.md)
for cache behavior and [appliance releases](appliance-releases.md) for boot evidence.
