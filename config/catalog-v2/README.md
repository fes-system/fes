# Official Catalog v2 publish spec

`official.toml` is the publisher spec for the official FES catalog
(`org.fes.official`, served from `https://catalog.fes-system.org/v2/{channel}`,
pinned key in `sources/FogCast/corecatalog/official.go`).

It records per core only what a sealed `.fcore` does not carry: `release_scope`,
`standing`, `core_class`, licence and media hints. `core_id`, version, platform,
programming profile, ABI and interfaces are read from each archive at publish
time, and a spec value that disagrees with the archive fails the publish.

## Core options

A native core can supply a `fes/options.json` file in its own source tree.
For a direct publish, point the core's `[[cores]]` row at that file relative
to the spec, using the same path on each supported board.

```toml
options_file = "../../sources/misteross/cores/fes-pcxt/fes/options.json"
```

Nightly also finds this file under each in-tree family's owned core directory
when the distribution omits `options_file`, and in each pinned family
repository at its pin. An explicit path takes precedence.

The publisher writes the declarations to `core-options.json`, a file beside
`index.json` with its own signature by the same key. Kits reject a whole index
on one unknown field, so the index itself never carries them: a kit too old to
know the file reads the index and shows no settings. Each declaration names the
exact package it belongs to.

The file must be regular UTF-8 JSON within 64 KiB, and the complete offline
record set must fit the existing 64 KiB limit. The `layout` names a required
1.x interface of the sealed package. Each option has its own settings word.
The runtime decides which words and values the interface accepts.

The [PC/XT declaration](../../sources/misteross/cores/fes-pcxt/fes/options.json)
shows display choices and the
[PC 386 declaration](../../sources/misteross/cores/fes-pc386/fes/options.json)
shows sound and processor choices. Keep keys and choice IDs stable across
label changes so saved overrides still resolve.

## Release scope

`release_scope` is the release plan as catalog data (fes-system/fes#1):

- `v1`: the first release families (ZX81, Spectrum, C64, Atari ST).
- `v2`: the PC lane (PC/XT, PC 386).
- `held-back`: listed only under Show all cores.

Tenfoot shows a core by default only when its saved catalog entry says `v1` or
`v2`. A core with no catalog entry (sideloaded) is held back.

Kits must run kit software that reads `release_scope` (fes-system/fes#11 and
later) before the catalog sets it. Older kits reject the whole index on unknown
fields.

## Publishing

1. Stage verified `.fcore` archives at the `archive` paths, relative to this
   file (`fcore/de10_nano/<core_id>.fcore`). A core without a produced
   archive must be removed from the spec for that publish. Archives are not
   committed.
2. From `sources/FogCast`:

   ```sh
   go run ./cmd/fes-catalog-publish publish \
     --spec ../../config/catalog-v2/official.toml \
     --key <official signing key> \
     --output <catalog output dir>
   go run ./cmd/fes-catalog-publish verify ...
   ```

   Set `channel` (`stable`, `experimental`, `nightly`) for the feed you publish.
3. Upload the output directory to the channel's base URL.

## OS images

An `[[os_images]]` entry names a descriptor and its payload
([ADR 0012](../../docs/adr/0012-os-images-follow-update-channels.md)). Write
the descriptor from the release directory or FIT, then list both:

```sh
go run ./cmd/fes-catalog-publish os-image --linux-release <release dir> \
  --output de25-linux.json
go run ./cmd/fes-catalog-publish os-image --fesos-fit <u-boot.itb> \
  --version <version> --fes-revision <full commit> --output de25-fesos.json
```

```toml
[[os_images]]
descriptor = "os/de25-linux.json"
payload = "os/de25-linux/rootfs.img"
release_notes = "..."
```

The publisher checks the payload against the descriptor, publishes it as a
blob, writes that blob URL into the descriptor and lists the descriptor blob
under the platform `<board>.<os>`. The entry ID defaults to
`<platform>-<version>`. Kits that do not read images ignore the list.

## Nightly channel key

Per [ADR 0010](../../docs/adr/0010-signing-key-hierarchy.md), stable and
experimental are signed with the pinned key, and nightly with a separate
online farm key. Kits pin only the root key
(`OfficialCatalogPublicKeyHex`); for the channels in
`OfficialDelegatedChannels` (nightly) they accept an index only when it is
signed by the key that `channel-key.json` beside it certifies:

```json
{"format": "fes-catalog-channel-key", "version": 1,
 "source_id": "org.fes.official", "channel": "nightly", "serial": 1,
 "public_key_hex": "<64 hex>", "issued_at": "<RFC3339>"}
```

`channel-key.json.sig` is the root key's Ed25519 signature over
`FES-CATALOG-CHANNEL-KEY-V1\n` followed by the exact file bytes. A
certificate names one source and one channel, so a leaked nightly key cannot
sign stable or experimental, and the root key does not sign a delegated
channel itself. Kits keep the highest serial they have accepted and refuse a
lower one, so rotation is: make a new farm key, issue a certificate with the
next serial, publish it with the next nightly. No kit update is needed.

The experimental cores feed
([ADR 0017](../../docs/adr/0017-experimental-cores-feed.md)) works the same way
with its own key: its certificate names source `org.fes.experimental` and
channel `experimental`.

Issue the certificate with the root key, then publish and verify nightly:

```sh
go run ./cmd/fes-catalog-publish channel-key \
  --root-key <official signing key> --source-id org.fes.official \
  --channel nightly --public-key <nightly public key> --serial 1 \
  --output <dir>
go run ./cmd/fes-catalog-publish verify --dir <nightly output> \
  --pubkey <official public key> --delegated --channel nightly --check-blobs
```

Copy `channel-key.json` and its `.sig` into every nightly output before
upload.

DE25 entries are separate `[[cores]]` rows with `[cores.compatibility]
platform = "de25_nano"` and their own archive at
`fcore/de25_nano/<core_id>.fcore`. A kit lists only the rows for its own
platform, so a DE25 row repeats its DE10 row with only the archive and
platform changed. Only cores with a sealed DE25 package (`de25_tier1` in
`docs/support-matrix.json`) get a DE25 row; stage that exact package.

`[cores.presentation]` is the launcher's machine copy: family label, Home
order, badge (`mark`), short `model`, media and start `hint`, disk drive,
the fixed `facts` the machine screen lists, and the `room` a family tile opens
(`example.core` for machines with a core screen; empty opens the shared system
setup). `maker` ("Sinclair") groups families under one heading on the
systems wall and `year` (four digits) is the machine's first release year;
kit software reads both from #168 on, so add them to this spec only once kits
run that build. Like `firmware_file`, older kit
software rejects an index that sets it, so keep it out of the live catalog
until kits run a build that reads it.

`family_id` groups variants of one machine; kits list the installed members
of the `zx81` family in the ZX81 setup picker with `description` as each
one's detail line (video standard, BASIC size, RAM). `media_profile.firmware_file` says, in words, which firmware file a user
supplies when FES cannot ship it; the firmware card shows it. Kit software
before this field rejects an index that sets it (strict decode), so publish it
only once kits run a build that reads it. `label` is the name kits show for an installed core (Home, the core library,
setup), so it is the plain machine name, without "FES" or variant packaging
detail. `config/core-library.toml` is the older v1 local catalog; keep
standing in step with it until that catalog is retired.
