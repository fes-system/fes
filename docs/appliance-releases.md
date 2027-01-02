# Appliance releases and automatic fallback

This extends the native appliance with versioned system images,
network updates and watchdog-bounded trial boots. FES assembles the files; the
selected FogCast agent manages transfers and the existing kit lease. It adds no
UI. Physical acceptance is recorded separately against exact artifact hashes.

**Hardware status:** bootstrap root switching passes isolated Linux tests. The
production watchdog helper passes five consecutive physical recoveries, a
three-minute stability check, and confirmation-close with three-minute stability.
The prepared 1 GiB card was subsequently booted on the designated kit; a good
network update and confirmation, invalid-init fallback, and rollback to factory
all passed. The exact live-card evidence is in
[the appliance release record](validation/2026-09-08-appliance-release.md).
The deterministic assembly receipts still mark their artifact hardware field
`not-run`; they do not replace the live-card record.
The [current candidate record](validation/2026-09-08-appliance-release.md) lists
the exact verified outputs and live acceptance scope.

The CLI defaults and ordinary examples below target DE10. The shared release,
bootstrap and card commands also accept an explicitly selected `de25-nano`
with a verified managed factory; see [DE25 selection](#de25-factory-selection).
Release export and storage support that same explicit board: FES
`export_release(..., board='de25-nano')` and the Go codec/store `ForBoard`
entry points. Their defaults remain DE10-only, and neither selects a board
from an uploaded manifest. A store pins its factory, staged and retained images
to the selected board and stable kernel. Image assembly must independently
verify the rootfs payload and ELF target before calling the exporter. This
does not qualify a DE25 bootstrap, native update/recovery or managed image;
the [normal-kit requirements](design/de25-linux-platform.md) remain open.
For a prepared DE25 release, `fes-update --board de25-nano` also requires the
authenticated target's reported board to match before upload, and the image
must contain a DE25/AArch64 software-base record. The target independently
pins its store to its immutable image's `/etc/fes-board` and CPU architecture;
an upload cannot select that board. Direct-root headless images still provide
no appliance-update service. The base storage helper's existing build target
accepts `FES_KIT_DATA_ARCH=aarch64`, retaining ARMv7 as its default.

The FES platform builder also supports
`build_static_arm(..., architecture='aarch64')`, and the existing bootstrap
assembler supports `assemble_bootstrap(..., board='de25-nano')`. Both require
explicit selection: default validation refuses an AArch64 executable or DE25
factory. Build provenance pins the CPU environment and selected sources. The
bootstrap writes `/etc/fes-board` into its immutable ext4 root; PID1 checks it
against the executing CPU before opening board-specific release storage.

Terasic's unchanged boot script supplies a partition-2 ext4 root, unlike DE10's
kernel-mounted loop root. The DE25 bootstrap admits the exact board/SoC and
root device, remounts that stable root read-only, then mounts partition 1 at
`/media/fat` with device, executable and set-ID use disabled. It reuses the
existing verified release selection and root-switching implementation. The
prepared kernel has the required loop/ext4/FAT/codepage support built in.
The [native DE25 watchdog proof](validation/2026-11-03-de25-watchdog/README.md)
passes stock DW watchdog expiry recovery both before programming and with MENU
scanout active. The DE25 guard checks the exact AArch64 board, stock watchdog0
device-tree address/driver and character-device identity, then uses the Linux
watchdog API. Cyclone V reset-register preparation remains DE10-only. The
approved SD bootstrap now passes an ordinary native boot and automatic
unconfirmed-trial fallback. A complete confirmed native update and managed
runtime readiness remain separate gates; the trial's display/runtime failure
is retained in that record.

The [bootstrap record](validation/2026-11-01-de25-appliance-bootstrap/README.md)
retains native/AArch64 CPU checks and a reproducible bootstrap image whose
manifest uses the existing headless rootfs as a binding fixture. That fixture
is not a managed factory or a bootable appliance card. Full DE25 factory/card
assembly and native boot/update/recovery remain open. The Make/CLI default
continues to select DE10; DE25 requires the explicit factory path below.

The shared disk constructor and two-pass reconstructor now also accept an
explicit DE25 selection. Its layout reserves a 2 GiB FAT partition for the
factory, Good, Previous and staged system images, and puts the shared 32 MiB
bootstrap in partition 2. It preserves the vendor's `u-boot.itb`, boot script,
reserved boot bytes, partition numbers and serial/root contract, while checking
the selected owner kernel/DTB and every owned FAT payload. The pinned formatter
uses 4,194,288 filesystem sectors within the 4,194,304-sector FAT partition;
verification requires the exact geometry and its 8 KiB zero tail.

This is the lower construction layer, with the
[disk-construction evidence](validation/2026-11-02-de25-managed-media/README.md).
The public release/media CLI still needs the actual admitted factory and its
image-level boot smoke evidence. Construction fixtures do not satisfy those
gates or establish a bootable normal kit. The existing release exporter has
not been given fabricated QEMU evidence or a headless-root substitution.

The DE25 builder now provides an
[actual AArch64 image boot check](validation/2026-11-02-de25-image-boot/README.md).
It boots the selected rootfs and its real kernel in QEMU, and the factory
producer binds its boot report/log into the factory receipt. The retained
managed-base intermediate passes the filesystem smoke. A subsequent
[D-Bus repair and fresh image boot](validation/2026-11-02-de25-dbus-rootfs/README.md)
also establishes responsive virtual system-bus startup. These do not supply
factory acceptance. The high-level release/media adapter now accepts explicit
DE25 receipt selection, requiring an admitted factory with its own successful
boot evidence and a freshly recomputed structural/package verification report.

## DE25 factory selection

Use the actual output of the existing DE25 `managed-factory` action. A managed
base, headless image, construction fixture or saved pass claim is refused.
The selected factory must retain its sealed MENU, matching owner kernel and
the original image producer's exact artifact hashes. The shared workflow runs
`verify-factory` and binds its report and real image boot log into release
provenance. Current factory receipts honestly record one image-build pass;
requesting two passes cannot promote that evidence.

```sh
make release APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory RELEASE_VERSION=0.2.0-dev.1
make bootstrap APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory RELEASE=/absolute/release
make appliance-media APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory \
  APPLIANCE_VENDOR_BOOT=/absolute/prepared-vendor-boot \
  RELEASE=/absolute/release BOOTSTRAP=/absolute/bootstrap OUTPUT=/absolute/card
```

Use `verify-appliance-media` with the same inputs to reconstruct and compare an
existing card file. The Python commands expose `--board de25-nano --factory`;
the profile is `de25-nano`, and card commands also require `--vendor-boot`.
Board selection is independent of all uploaded or supplied JSON. The default
DE10 path rejects DE25 factory arguments. DE25 uses the existing media lease,
static AArch64 bootstrap builder and two-pass regular-file card constructor,
preserving Terasic's locked boot dependencies and owner Image/DTB.
`BOARD=de25-nano` also sets the appliance board default, so it can be shared
with the [image commands](image-artifacts.md#de25-image-and-export-commands).
`APPLIANCE_BOARD` remains an explicit override for appliance commands;
`APPLIANCE_FACTORY` is still required.

The [workflow evidence](validation/2026-11-02-de25-appliance-workflow/README.md)
distinguishes the initial routing/integrity fixtures from actual public refusals.
The [Terasic-based factory proof](validation/2026-11-03-de25-terasic-managed-factory/README.md)
now produces a complete factory, real kernel/rootfs virtual boot, release,
boot selector and matching independent card constructions. Native
boot, watchdog, updates, peripherals and MENU/catalog ZX81 remain required.
These commands do not write a physical device or authorize deployment.

## Build once from selected inputs

Start with clean selected component checkouts, then run the existing integration
checks and stabilized image build:

```sh
make check
make build
make verify
make release RELEASE_VERSION=0.2.0-dev.1
```

The release command prints an immutable directory containing `rootfs.img`,
`release.json`, and external verification provenance. Its default location,
`out/<profile>/appliance/releases/<rootfs-sha256>/<manifest-sha256>-<passes>pass/`,
keeps one- and two-pass evidence for the same image and version apart. It
requires the existing verified image receipt, structural checks and QEMU
packaging result. On DE10 it also places the image's corresponding-source
archive, `linux-sources.tar`, read-only in the `<rootfs-sha256>` directory
beside the sealed release. Its SHA-256 must match `sources_sha256` in the
image's `reproducibility.txt`. The image build packs it from Buildroot
`legal-info` for the image packages and toolchain, the `fes_window` module
source, and a `SOURCE.md` naming the exact upstream kernel and kernel module
sources and where U-Boot comes from. The U-Boot hashes stay in the release
revision's `boot-media.lock.toml`, because one image can ship with more than
one boot-media lock. Nothing publishes it yet ([#79](https://github.com/fes-system/fes/issues/79)). Its FES revision identifies the actual cold build; later
documentation or assembly-only commits do not force recompilation when selected
sources and build recipe match.

The kernel and validated FPGA bundles retain their existing locks and cached
artifacts. OS builds use one pass by default. Request `IMAGE_PASSES=2` consistently
for build, verify and release when checking two independent rootfs builds for
reproducibility; use `make dev` for incremental development. Each ordinary update
ships only the new system image and manifest.
The release manifest binds the kernel hash, board, bootstrap ABI, version, and
exact FES/FogCast/runtime revisions. It never embeds the rootfs's own hash inside
that rootfs. `image_passes` stays in the release evidence sidecar. A one-pass
development release records `1` there and preserves the requested version. The manifest
keeps the legacy field set so an already deployed agent can stage it.
`manifest_format` is `major.minor`; readers treat a missing value as `1.0`.
The same major with a higher minor may add unknown optional fields, which the
update path ignores and logs. An unknown major is rejected.

## Create a bootable appliance card file

Use the printed release directory to assemble the stable bootstrap and card:

```sh
make bootstrap RELEASE=/absolute/path/to/release-directory
make appliance-media RELEASE=/absolute/path/to/release-directory \
  BOOTSTRAP=/absolute/path/to/bootstrap-directory \
  OUTPUT=/absolute/path/to/new-card-directory
make verify-appliance-media RELEASE=/absolute/path/to/release-directory \
  BOOTSTRAP=/absolute/path/to/bootstrap-directory \
  OUTPUT=/absolute/path/to/new-card-directory
```

`make bootstrap` builds the static ARM `fes-boot` binary from FES `platform/`
against the selected FogCast `appliance` module. Bootstrap evidence records the
platform tree identity, appliance-module content identity, selected FogCast
revision, Go toolchain identity and exact build flags. Retained bootstrap
verification rejects a stale platform or appliance-module identity. Absolute
checkout paths are not stored in receipts or manifests.

The DE25 bootstrap also includes the checked-in Realtek USB Bluetooth firmware
and its licence in `/lib/firmware/rtl_bt`. Its built-in USB driver can probe before
the managed root is mounted, so firmware in that later root alone is insufficient.
The assembler verifies the closed checksum inventory before construction and
reads every file back from both independently constructed bootstrap files.
Firmware and checksum-manifest hashes enter the bootstrap identity and retained
source checks. This packaging change still requires native Bluetooth acceptance.

`card.img` is a file, never an automatic block-device write. The directory also
contains external evidence. Both commands use the existing exclusive media lease;
verification reconstructs the complete card bytes using the same source-bound
inputs and provisioning. Unknown files, hidden changed bytes, stale provenance
or different credentials fail verification. Outputs containing credentials are
owner-only. Keep them private.

The default automatically generates agent and launcher configuration from the
existing private host configuration, as the conventional media builder does.
The operator does not create configuration files on the card. For intentional
unprovisioned CI media use `scripts/appliance_media.py build --unprovisioned`
with the same release/bootstrap/output arguments; such a card
[provisions itself on first boot](bootable-media.md#first-boot-of-an-unprovisioned-card).
An explicit `--agent-config`
supports nonstandard provisioning. The legacy `make media` path remains available
for direct-root images.

### Pack the source code of a DE25 card

A public DE25 card needs the source code of what it carries beside it
([#80](https://github.com/fes-system/fes/issues/80)):

```sh
python3 scripts/de25_sources_archive.py --factory /path/managed-factory \
  --cache /path/de25-linux-cache --repositories /path/clones --output /path/fes-de25-sources.tar
```

The archive belongs to that one factory output. It holds Buildroot's
`legal-info` for the image and the compiler that built it, the exact Linux,
U-Boot and Trusted Firmware-A sources, the sources of the free firmware in the
kit software, FES at every commit the image's own programs and its boot flash
contents came from, and a
`SOURCE.md` that explains them. The tool runs in the
builder that made the image, takes that image's own FES commit for the
configuration, and stops if a package or a source commit is missing. It changes
no image input, so no image has to be rebuilt for it.

Verify a packed DE25 archive offline with `--verify` (and optional
`--rootfs-sha256` and `--sha256`), then place it beside a sealed DE25 release
without modifying the release bundle:

```sh
python3 scripts/de25_sources_archive.py --verify /path/fes-de25-sources.tar \
  --rootfs-sha256 ROOTFS_SHA256
make release APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory \
  APPLIANCE_SOURCES_ARCHIVE=/path/fes-de25-sources.tar \
  RELEASE_VERSION=0.2.0-dev.1
```

### Verify, stage and check public source release assets

`scripts/release_sources.py` keeps the sealed release directory unchanged
(`require_sealed_bundle`) while keying each corresponding-source archive by
board and rootfs SHA-256 for public hosting on `fes-system/fes`
([#79](https://github.com/fes-system/fes/issues/79)):

```sh
python3 scripts/release_sources.py verify --board de25-nano --release /absolute/release
python3 scripts/release_sources.py stage --board de25-nano --release /absolute/release \
  --tag os-v0.2.0 --output /absolute/release-assets
python3 scripts/release_sources.py check-published \
  --metadata /absolute/release-assets/linux-sources-de25-nano-ROOTFS_SHA256.tar.json
```

`stage` writes `linux-sources-<board>-<rootfs-sha256>.tar`, its `.sha256`
sidecar and its `.json` metadata naming the canonical
`https://github.com/fes-system/fes/releases/download/<tag>/<asset>` URL.
For DE10 releases, pass `--image-output /absolute/out/<profile>` to `verify`
and `stage` so the archive digest is bound to the sealed release via
`image.json` and `reproducibility.txt`. Staging rejects output directories
that resolve inside the sealed release directory.
`check-published` rejects drafts, missing checksum sidecars, non-`fes-system/fes`
URLs, mismatched sizes or mismatched SHA-256 digests. It never uploads assets.

### Pack a card for public download

`scripts/card_download.py` turns an unprovisioned card image into the files a
user downloads:

```sh
python3 scripts/card_download.py --image /path/card/card.img --board de25-nano \
  --version 0.3.0 --revision FES_COMMIT --output /path/download
```

To assemble and pack a **FesOS-first dual-boot DE25-Nano card** (both FesOS
and Linux maintained at parity, per [ADR 0018](adr/0018-de25-dual-os-parity.md)), pass the
selector and FesOS U-Boot builds:

```sh
python3 scripts/card_download.py --image /path/linux-card/card.img --board de25-nano \
  --selector-uboot-build /abs/selector --fesos-uboot-build /abs/tamago \
  --fesos-staging /abs/start-files --version 0.3.0 --revision FES_COMMIT --output /path/download
```

Dual-boot packing defaults `--default-os` to `fesos` (pass `--default-os linux`
to override), supports optional `--boot-splash` and `--no-boot-splash`, records
`dualboot` metadata in `release.json`, checks the input Linux card before
assembly, and re-checks the assembled card afterward.

`--fesos-staging` is required. FesOS stops before its menu if one of these files
is missing, so the tool refuses a card without them. It checks the digests and
package IDs they hold, and that the menu fits the hardware the FesOS build was
compiled for:

| File in the staging directory | What it is |
| --- | --- |
| `FES/CORESEL.JSN`, `FES/UI.JSON` | the cores that come with the card, and their titles; both lists may be empty |
| `FES/MENUSEL.JSN` | the one menu package to start |
| `FES/MENU.FCP`, `FES/MENU.JSN` | that package and its description |

Take them from the output of `platform/embedded/fesos/cmd/stage-installer` for
the same FesOS build. Leave out its `FES/PREFS.JSON`, which belongs to one card,
and any core or ROM that may not be passed on. `FES/BOOTSEED.BIN` is never part
of a download, because every card would share it; Linux makes it on the kit.

The new directory holds `fes-BOARD-VERSION.img.gz`, its `.sha256` file, a short
`README.txt` for the user, and `release.json` with the sizes and digests of the
download, the image and every file on the card's boot volume. Raspberry Pi
Imager and balenaEtcher write `.img.gz` files directly.

It refuses an image that belongs to one card: an agent or launcher
configuration, a target ID, developer mode settings, SSH host keys or
authorized keys, a FesOS identity, token, boot seed, static network
configuration, preferences, trial/rollback/fsck state, a `next=` dual-boot
override, a partial dual-boot layout, a stored Ethernet address, a data
partition, or a credential anywhere in the raw image, including deleted files.
It reads the packed file back and compares it with the checked image. It
uploads nothing.

The appliance layout `de10-nano-appliance-1g-v1` expands FAT partition 1 to 1 GiB
and places the unchanged A2 boot partition immediately after it. FAT starts at
sector 2048; A2 starts at sector 2099200. The disk file is 1,075,838,976 bytes.
The assembler still emits that fixed image. Leftover capacity on a larger card
is a live mutation: `scripts/appliance_expand_dry_run.py` can add aligned p3
ext4 labelled `FESDATA3` without moving A2 or rewriting FAT. It sizes p3 to the
card in the admitted reader; `--card-bytes`, if given, must match that card.
FogCast bind-mounts cache, saves, core-data, launcher-cache, evidence and
disk-images from that partition, and bind-mounts `/media/fat/games` from its
`games` directory.
Existing FAT files are copied only when the p3 destination is absent. With no
FESDATA3 partition, game libraries and other mutable trees stay on FAT. The
bootloader, kernel and boot environment retain their locked bytes. The
kernel mounts `/linux/linux.img`, now the small stable bootstrap. Factory system
bytes live at `/fogcast/releases/images/<sha256>.img`; the corresponding manifest
is present on FAT and baked into the bootstrap. FAT `/idle.rbf` (the core the
derived U-Boot programs as `core=idle.rbf`), kernel, agent and launcher
configuration are included. On first boot no state file is necessary:
the verified factory is selected, then the native services start normally.

Fresh DE25 appliance cards also need the leftover-capacity data partition before
managed package installation or software updates. Their fixed layout is
`de25-nano-appliance-2g-v1`: 2 GiB FAT followed by the 32 MiB ext4 bootstrap.
The shared expand command selects that geometry explicitly with
`--board de25-nano`. It requires the retained, verified regular card image and
its SHA-256. Its physical target is the removable
`/dev/disk/by-id/usb-Generic_STORAGE_DEVICE-0:0` reader, with no mounted
partitions. Plan against the exact card capacity reported by the kernel:

```sh
python3 scripts/appliance_expand_dry_run.py plan --board de25-nano \
  --base-image /absolute/private/card.img --base-sha256 VERIFIED_CARD_SHA256 \
  --card-bytes CARD_BYTES
```

With the trial card in the reader, apply and independently verify before
putting it in the board:

```sh
umask 077
sudo env WRITE_GO=1 python3 scripts/appliance_expand_dry_run.py apply \
  --board de25-nano --image /dev/disk/by-id/usb-Generic_STORAGE_DEVICE-0:0 \
  --base-image /absolute/private/card.img --base-sha256 VERIFIED_CARD_SHA256 \
  --card-bytes CARD_BYTES > /absolute/private/de25-data.json
sudo python3 scripts/appliance_expand_dry_run.py verify --board de25-nano \
  --image /dev/disk/by-id/usb-Generic_STORAGE_DEVICE-0:0 \
  --base-image /absolute/private/card.img --base-sha256 VERIFIED_CARD_SHA256 \
  --card-bytes CARD_BYTES --data-receipt /absolute/private/de25-data.json
```

The DE25 operation adds only aligned partition 3, formats it as ext4 labelled
`FESDATA3`, and leaves the Terasic MBR boot bytes and both existing partition
descriptors intact. The bootstrap must match the verified reference under the
`ext4-mount-read-bookkeeping-v1` rule: only mount times/counts, the recorded
root mountpoint, write statistics and allocated-file access timestamps may
differ after a boot. The exact FES bootstrap filesystem profile is required;
file data, permissions, modification/change times, allocation and filesystem
state remain protected. These field definitions follow the Linux
[superblock](https://www.kernel.org/doc/html/latest/filesystems/ext4/super.html)
and [inode](https://www.kernel.org/doc/html/latest/filesystems/ext4/inodes.html)
formats. The current FAT may contain first-boot identity and SSH state. Both partitions
are hashed before and after formatting and must remain unchanged. Existing
third/fourth partitions, a replaced reader, mounted devices, mismatched
capacity or a different bootstrap are refused. The apply receipt binds the
reader instance, geometry, protected hashes and new filesystem. Verification
is for that unmounted reader session, before a boot changes mutable data.
The board's supplied BusyBox formatter is insufficient for this ext4 setup.
The reader host needs full ext4 format/check tools and `blockdev`; all are
checked before any partition-table write, and the new volume passes
`e2fsck -fn` before success is recorded.
After startup the normal data helper mounts and prepares the existing volume;
it does not create missing partitions.

The release store keeps the confirmed current image, one verified fallback
and the factory image as a final recovery anchor. A newly staged image can
temporarily add another release while an update is pending or on trial. Once confirmation succeeds, the store removes superseded
images, while preserving the boot-ticket image and every release image that
currently backs a loop device. The bootstrap keeps `boot.json` on its stable
three-field schema for older target agents and writes the fallback hash in an
adjacent `boot-fallback.json` record bound to the boot ID and image hash. A
damaged selection-state file can still boot a verified image from FAT.

When the release volume already has room for the new image, a 1 MiB margin,
and the splash staged at confirmation (an idle core up to 8 MiB, its sidecar,
and a temporary copy), staging writes and verifies it there before pruning
superseded releases.
When it does not, staging first verifies the upload on a different filesystem
that is not tmpfs or ramfs and has room for the image plus that margin. On
the kit that filesystem is the mounted FESDATA3 volume or a FogCast directory
bind-mounted from it. A truncated or corrupt upload removes only that
temporary file and leaves every release in place. A spill file left behind
when that write is interrupted is removed on the next stage, before free
space is measured. After verification, staging
deletes unreferenced release images oldest first until the new image, margin
and splash reserve fit, then copies the verified file into the release store.
If that is not enough, staging gives up the previous image, which confirming
the new image would drop anyway. It does so only when that makes enough room,
the known-good and factory images both verify, no update or rollback is
pending, and the previous image is neither marked to keep nor mounted. Until
the new image is confirmed, the kit then falls back to known-good and to the
factory image.
After publication it prunes superseded releases under the retention policy. It
keeps the factory image, known-good, previous, pending and trial selections,
the image named by `boot.json`, and every release image in the store that
currently backs a loop device. Staging does not change the boot selection and
does not remove bootloader files. If no qualifying filesystem can hold the
upload, or the retained images still leave too little free space, staging
fails with insufficient storage and keeps every retained image. The conventional 256 MiB
layout is unchanged and is too small for this appliance update workflow.

Release images remain on FAT. Moving previous, pending and trial release
files to FESDATA3, with a read-only p3 bootstrap mount and a FAT known-good
fallback when that mount fails, remains follow-up work. FESDATA3 currently
provides the game library and mutable data storage.

Writing a physical card still requires exact-device authorization and the kit
sharing procedure. A new installation of the bootstrap is distinct from an
ordinary network update. Preserve the last named working rootfs during any
one-time conversion of a direct-root card: never replace/unlink a mounted FAT
image's last filename. Existing saves/configuration remain outside the images.

## Publish to an update channel

Update channels list OS images in the catalog's `os_images`
([ADR 0012](adr/0012-os-images-follow-update-channels.md)). Each entry names an
`fes.os-image` descriptor that carries `release.json`, the image's
`/etc/fes/software-base.json` and what the card must already have (the
bootstrap ABI and kernel). Write it from the release directory with
`fes-catalog-publish os-image --linux-release` and list it with the image in
the publisher spec ([publish spec](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/README.md#os-images)).
Nightly lists kit-tested images from `main`; stable lists promoted nightly
images. Managed Linux kits follow the list: Tenfoot downloads and stages a
newer image of the kit's channel, applies it after 15 minutes with no input
and no game, and confirms the trial from the new image. Settings > System
image does the same on request ([kit side](../sources/FogCast/docs/ARCHITECTURE.md)).
Use `fes-update` below for images outside a channel and for recovery.

## Update and recover

Use the selected FogCast operator client with the existing private host config:

```sh
make -C /absolute/path/to/FogCast build-fes-update
/absolute/path/to/FogCast/bin/fes-update --action status
/absolute/path/to/FogCast/bin/fes-update --action update \
  --release /absolute/path/to/release-directory
/absolute/path/to/FogCast/bin/fes-update --action rollback
```

Software goes before the image. Before uploading, `update` reads the image's
`/etc/fes/software-base.json` and refuses an image whose required interfaces the
kit's selected software bundle does not accept; install and activate a bundle
that accepts them first. A bundle built for another base contract cannot go
first, so that update proceeds with a notice and the image runs its factory
software until a bundle built for it is activated
([image compatibility](kit-software-releases.md#image-compatibility)).

The client acquires and renews the existing lease. Activation stops the runtime,
persists supported saves, neutralizes input/cast and records the pending image
before reboot. It observes the changed authenticated boot and expected image,
waits for startup cleanup, obtains fresh ownership and confirms raw native idle.
Lost responses are observed without replaying activation. Keep the client running
through confirmation; another owner is never automatically displaced.

The stable bootstrap consumes one trial before executing it and runs a hardware
watchdog guard independently of the replaceable rootfs. Missing/broken init,
failure to start services/networking, a hung candidate, or a disappearing host
cannot confirm themselves. The trial deadline is 180 seconds plus hardware reset
latency. An unconfirmed trial returns to the verified known-good image. If that
image fails verification or preparation, the bootstrap tries its verified
previous release before factory. A rejected trial and fallback are recorded so
future updates and rollback refer to the image actually booted.

Rollback selects the previous confirmed release as a new protected trial.
Corrupt/torn selection state chooses factory and preserves the corrupt record
for repair. Updates never replace bootstrap, kernel, U-Boot, credentials or
saves, and they do not rewrite `u-boot.txt`. Confirmation copies the confirmed
image's sealed idle core to FAT `/idle.rbf`. Recovery assumes the stable boot
files and the card/watchdog hardware still work. A change to U-Boot still needs
new media ([bootable media](bootable-media.md#u-boot-and-the-fat-idle-core)). A
card provisioned with the earlier `core=menu.rbf` U-Boot keeps FAT `/menu.rbf`
and that boot layout until it is reprovisioned; updates do not delete it.

See the selected FogCast `docs/appliance-updates.md` for the target routes and
`docs/ARCHITECTURE.md` for the bootstrap/store/coordinator source entry points.
