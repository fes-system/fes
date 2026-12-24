# Schemas

## Core bundle manifest format 2

[`schema/core-bundle-v2.json`](../schema/core-bundle-v2.json) is the Draft
2020-12 structural schema for a parsed format-2 `manifest.toml`. It requires
only the declared fields and rejects unknown fields. ABI and interface IDs are
validated as well-formed IDs; compatibility with a runtime registry is a
separate consumer decision, so an unknown but well-formed ABI remains
inspectable.

The root contains `format = 2` and the tables `core`, `target`, `payload`,
`abi`, `interfaces`, and `build`. `core.system` is the only optional field. A
non-MiSTer package may omit it, and `interfaces` may be empty.

- Core, ABI, interface, platform, profile, and optional system IDs match
  `[a-z][a-z0-9_.-]{0,95}`.
- Core names contain 1 through 128 UTF-8 bytes. Descriptions contain at most
  2,048 UTF-8 bytes and may be empty. Full SemVer 2.0.0 syntax is accepted for
  `core.version`, including prerelease and build metadata.
- ABI and interface majors are 1 through 65,535; minors are 0 through 65,535.
  The TOML values must be integers, not integral floats or Booleans.
- Payloads are named `core.rbf`, contain 1 through 33,554,432 bytes, and carry
  their exact size and lowercase SHA-256 digest.
- Retained format-2 inspection recognizes the exact targets `de10_nano` /
  `5CSEBA6U23I7` and `de25_nano` / `A5EB013BB23BE4SCS`. Recognition does not
  register a programming profile or establish hardware compatibility. Formats
  3 also supports the bounded Nano firmware encodings described below. Format 4
  remains restricted to the Cyclone V target and its ROM-map encoding.
- Build IDs are 32 lowercase hex digits. Revisions are full 40-hex Git commits,
  recipe hashes are 64 lowercase hex digits, repositories are HTTPS URLs without
  embedded credentials, and toolchain descriptions contain 1 through 1,024
  UTF-8 bytes.
- Every string excludes control characters. A manifest contains 1 through
  65,536 bytes and must be valid UTF-8 and TOML.

JSON Schema counts Unicode code points rather than UTF-8 bytes. The schema
records byte bounds with `x-fes-maxUtf8Bytes`; readers enforce those bounds on
the decoded TOML strings. Readers also reject duplicate TOML keys, duplicate
interface IDs, non-integer TOML scalars where integers are required, and payload
size or digest mismatches. These are semantic checks rather than TOML
reserialization rules.

The package identity is lowercase SHA-256 over
`FES-CORE-PACKAGE-2\n`, then a little-endian 64-bit manifest length and the
exact manifest bytes, then a little-endian 64-bit payload length and the exact
payload bytes. Manifest bytes are never normalized before hashing.

[`testdata/core-bundle-v2/cases.json`](../testdata/core-bundle-v2/cases.json)
indexes positive and negative fixtures. Paths are relative to that directory.
Valid entries include their package identity; invalid entries include a reason.
The fixture payload is synthetic test-only data and must never be deployed.
Positive fixtures include literal strings, dotted keys, inline tables, full
SemVer, and exact multibyte bounds so consumers test TOML meaning rather than a
single canonical spelling.

## Core bundle manifest format 3 and ROM map format 1

[`schema/core-bundle-v3.json`](../schema/core-bundle-v3.json) extends the same
closed fields and semantic restrictions as format 2 with `format = 3` and a
required `[rom]` table. Format 2 rejects that table and retains its original
identity domain. Format 3 requires exactly these ROM keys:

| Key | Meaning and constraints |
| --- | --- |
| `id` | Normal identifier `[a-z][a-z0-9_.-]{0,95}` |
| `role` | `firmware` or `cartridge` |
| `source_size` | Integer from 1024, divisible by 1024: at most 262144 for a ROM written into the bitstream, at most 1048576 for a DE25 firmware upload (below) |
| `file` | Exactly `rom-map.json` |
| `size` | Exact map byte length, integer 1 through 33554432 |
| `sha256` | Exact map digest, 64 lowercase hexadecimal characters |

A format-3 directory contains exactly `manifest.toml`, `core.rbf`, and
`rom-map.json`, all regular non-symlink files. Its uncompressed restricted ustar
archive is at most 65 MiB and contains exactly those three regular members in
that order. Headers use mode 0644, UID/GID/mtime zero, empty owner/group/link
names, canonical octal sizes, and no extensions or prefixes. Header bytes must
match canonical POSIX ustar encoding. Member padding is zero, and the archive
ends with exactly two zero blocks. Format 2 retains its two members and 33 MiB
archive bound.

The identity is lowercase SHA-256 of `FES-CORE-PACKAGE-3\n`, followed by
LE64(manifest length), exact manifest bytes, LE64(RBF length), exact RBF bytes,
LE64(map length), and exact map bytes. No member is normalized before hashing.
The ROM map is trusted producer metadata sealed into this identity; uploaded
ROM content must never supply or replace it.

For `de25_nano` / `A5EB013BB23BE4SCS`, format 3 declares one `firmware` ROM
whose source is delivered separately at launch; the FPGA payload stays
byte-identical. The package requires exactly one of two transport interfaces,
and that interface fixes the map encoding and the source sizes:

| Required interface | Map `encoding` | `source_size` | Delivery |
| --- | --- | --- | --- |
| `fes.embedded.rom` 1.0 | `cpu-csr-v1` | exactly 4096 or 8192 | the held-ROM endpoint |
| `fes.fabric.firmware-upload` 1.0 | `gp-firmware-upload-v1` | 1024 through 1048576 (the endpoint's `FesFirmwareUploadMaxBytes`), divisible by 1024 | [launch-time upload](firmware-upload.md) over the fes.computer mailbox |

Declaring both, neither, either one as optional or at another version, or a
map encoding that is not the declared interface's, rejects. The map is at most
1024 encoded bytes with exactly five keys: `format` (integer 1), `device`
(`A5EB013BB23BE4SCS`), `encoding`, `base_sha256` (the unmodified payload
digest) and `source_size` (the declared firmware size). Duplicate, unknown,
missing, noninteger and trailing JSON values reject. There are no blocks, CRAM
destinations, CPU addresses or bridge masks. A compatible runtime delivers the
retained source while execution is held. The existing package identity and
retained activation receipt bind that source and unchanged payload: the
receipt's programmed digest and size are the payload's. The package does not
name the source's digest, so the receipt's source SHA-256 is the identity the
runtime verifies the delivered bytes against. This is not an Agilex bitstream
patcher or a profile registration; runtime admission of a declared core is the
runtime's own per-core contract. Nano format 4, cartridge delivery and
Cyclone V part composition reject.

[`schema/rom-map-v1.json`](../schema/rom-map-v1.json) defines the map structure.
For Cyclone V its exact root keys are `format` (integer 1), `device` (`5CSEBA6U23I7`),
`encoding` (`m10k-1024x10-v1`), `base_sha256` (the manifest payload digest),
`source_size` (the manifest ROM source size), and `blocks`. UTF-8 JSON must
have unique keys, no trailing document, and exact integer scalars: Boolean,
floating-point and nonfinite numbers are rejected. Unknown or missing fields
and nulls are rejected at every structured level.

There are exactly `source_size / 1024` blocks, from 1 through 256. A block has
exactly `bel`, `source_offset`, and `word_bits`. BEL labels are unique, nonempty
strings of at most 64 UTF-8 bytes without control characters. Source offsets
are unique, nonnegative multiples of 1024; each covers 1024 bytes within the
source. Together the blocks cover the complete source exactly once.
`word_bits` contains exactly 256 arrays, each with exactly 40 integer physical
destinations in Mistral stored-bit order. Each destination lies in
`[32 * 7605, 7605 * 7024)` and is globally unique across the map. These are
linear CRAM bit addresses, not compressed RBF offsets. Python and Go host
inspectors validate map length, digest, structure and bindings without decoding
frames. The physical C++ runtime inspector validates only the sealed member
length/digest, manifest metadata and package identity; it does not parse map
semantics and refuses activation of format-3 packages. The linker separately
validates frame encoding and blank ROM destinations before patching.

[`testdata/core-bundle-v3/cases.json`](../testdata/core-bundle-v3/cases.json)
indexes synthetic conformance data: `manifest`, `payload`, and `rom_map` are
relative file paths; positives carry `package_id`, negatives carry `reason`
and `validation_layer`. `package` failures concern member/manifest/digest
validation; `rom_map` failures concern JSON map semantics after package hashes
pass. A target reader that only validates sealed bytes must distinguish those
layers and must not claim JSON semantic validation. Full host readers reject
both. The synthetic RBF is not hardware-valid. Its map has one synthetic block
(two for cross-block overlap tests); the payload digest remains bound correctly.
Generate with `python3 scripts/core_bundle_v3_fixtures.py`; `--check` verifies
exact checked-in bytes. The format-2 corpus and its identities are unchanged.

## Core bundle manifest format 4

[`schema/core-bundle-v4.json`](../schema/core-bundle-v4.json) preserves the
format-3 sealed base RBF and ROM-map format, but replaces `[rom]` with exactly
two ordered `[[roms]]` entries and a separate `[rom_map]` descriptor. The first
entry has role `firmware`, the second `cartridge`; IDs are unique. Each source
has an exact integer size from 1,024 through 262,144 bytes divisible by 1,024.
The firmware offset is zero and the cartridge offset equals the firmware size;
the combined size is at most 262,144 bytes. Readers verify those semantic
constraints and require the ROM map's `source_size` to equal the combined size.
`[rom_map]` has exactly `file = "rom-map.json"`, its exact byte size (1 through
33,554,432), and its lowercase SHA-256 digest. Format 3 continues to reject
`[[roms]]`, and format 4 rejects `[rom]`.

Directories and canonical restricted ustar archives contain exactly
`manifest.toml`, `core.rbf`, and `rom-map.json`, in that archive order and with
the same canonical header and padding rules as format 3. The 65 MiB archive
bound remains. The package ID hashes `FES-CORE-PACKAGE-4\n`, followed by the
LE64 byte length and exact bytes of each of those three members in order.
Format-2 and format-3 package identities are unchanged.

[`testdata/core-bundle-v4/cases.json`](../testdata/core-bundle-v4/cases.json)
indexes a synthetic 2 KiB two-source fixture and malformed cases. Its payload
is not hardware-valid. Generate it with
`python3 scripts/core_bundle_v4_fixtures.py`; `--check` verifies the checked-in
bytes. The production Coleco 8 KiB BIOS and 128 KiB cartridge requirements are
verified by the Coleco producer and tests, not by these small shared fixtures.

## Package schema `mister-packages.v1`

Every package file starts with:

```yaml
schema: mister-packages.v1
kind: platform | board | soc | cpu | register_bank | abi | fabric | programming_profiles
id: unique.dot.or.slash.free.id
```

Paths in a platform file are relative to `packages/`.

Hex values are YAML scalars such as `0xff706000`. The loader accepts
`0x` hex or decimal.

## platform

Selects one board, one SoC, and one CPU. There is no instance graph and
no connection list.

```yaml
kind: platform
id: de10_nano
board: board/de10_nano.yaml
soc: soc/cyclone_v.yaml
cpu: cpu/arm_cyclone_v.yaml
```

## board

Vendor, FPGA part, clocks, and pins. Pins are descriptive; this schema
does not generate XDC or Quartus constraints.

`validate` and `report` accept a standalone board without a platform, SoC or
CPU definition. `emit-c`, `emit-cpp`, `emit-go` and `emit-verilog` do not accept boards.
Board identifiers follow the ABI identifier grammar. Vendor, FPGA family and
device are required. At least one clock is required, and each clock names its
physical pin, I/O standard and positive frequency in Hz. Every additional pin
names its physical pin, I/O standard and `input`, `output` or `inout` direction.
Names and physical pins are unique across both lists. Board loading rejects
unknown fields and multiple YAML documents; platform loading applies the same
board validation.

The DE25-Nano board definition describes the initial FPGA bring-up pins only.
It does not declare an Agilex 5 SoC register map, programming profile, image or
runtime support. Those require separate verified hardware contracts.

## soc

Physical windows (base and size), AXI-style buses, and named register
banks. A bank has a base address and a `registers:` file path.

Windows exist because register banks only expose a base. Main_MiSTer and
the native runtime map whole `/dev/mem` apertures.

## cpu

Target triple, architecture, width, and core count. This is emit context,
not a compiler.

## register_bank

A list of registers with offsets, optional `address_symbols`, optional
whole-register `writes`, and fields.

```yaml
kind: register_bank
id: cyclone_v.fpga_manager
registers:
  - name: STAT
    offset: 0x0
    address_symbols: [kFpgaStatusAddress]
    fields:
      - name: MODE
        bits: "2:0"
        mask_symbol: kFpgaModeMask
        values:
          - symbol: kFpgaModeReset
            value: 0x1
      - name: MSEL
        bits: "7:3"
        mask_symbol: kFpgaMselMask
        shift_symbol: kFpgaMselShift
```

`bits` is `hi:lo` or a single bit. The emitter computes mask and shift
from that range.

Field `values` default to **field** placement (the unshifted number, as
`kFpgaModeReset = 0x1`). `placement: register` shifts the value into the
register (`kFpgaCoreReset = 0x40000000`).

`writes` are named constants for whole-register values that are not a
bitfield encoding (`kSdrFpgaPortsEnabled = 0x3fff`).

`address_symbols` may list more than one name when two runtime headers
share an address (`kFpgaGpoAddress` and `kSpiGpoAddress`).

## abi

An ABI describes a versioned wire contract. It contains no MMIO addresses,
bridge settings, reset scripts, or executable programming instructions.

```yaml
kind: abi
id: fes.simple-game
major: 1
minor: 0
tag: 1
constants:
  - name: FesGpSignature
    value: 0xf5000000
interfaces:
  - id: fes.gamepad
    major: 1
    minor: 0
    capability_bit: 0
```

ABI and interface IDs use `[a-z][a-z0-9_.-]{0,95}`. ABI and interface majors
are 1 through 65,535, minors are 0 through 65,535, capability bits are 0
through 31, and constant values are unsigned 32-bit integers. Constant names,
interface IDs, and capability bits are unique within an ABI. `tag` is optional
and reads as zero when absent: `mister` 1.0 has no fabricated FES GP
live-identity tag, while `fes.simple-game` has tag 1.

`packages/abi/fes_simple_game.yaml` owns the FES GP signature,
request/ACK/error masks, identity words and indices, opcodes, error replies,
button masks, and interface capability assignments. The C++ and Go emitters
preserve its `FesGp` names; the Verilog emitter converts them to guarded
`FES_GP_*` macros.

`packages/abi/fes_simple_computer.yaml` is a second FES GP ABI on the same
mailbox layout: tag 2, required interfaces `fes.keyboard` 1.0 (bit 0),
`fes.video.fixed-720p60` 1.0 (bit 1), and `fes.media.blob` 1.0 (bit 2).
Opcodes 2–6 are execution hold/release, keyboard-row writes, and a 1..16384
byte media blob (begin/data/commit). Error 4 is invalid state. Constant names
use the `FesSimpleComputer` prefix so generated consumers can include both
ABIs in one translation unit. `testdata/fes-simple-computer-v1/exchanges.json`
is the contiguous golden mailbox sequence for that ABI.

Media begin/data/commit do not require execution reset held. Holding reset
through the transfer is launch-time runtime policy for the primary `.p` bind.
A mid-session replace on an active generation leaves execution released so
RAM, expansion composition and the spliced machine ROM stay intact. Media
begin with `FesSimpleComputerMediaEjectIndex` and argument 0 clears
committed readiness (eject) so the next empty `LOAD ""` reports `0/0`.
Begin on the control index with argument 0 remains invalid argument (golden
wire fixture). While the ZX81 tape-loader is copying (`media_busy`), begin
and eject reject with error 4 rather than aborting the copy. See
FES [`docs/zx81-tape-media.md`](../../../docs/zx81-tape-media.md).

## fabric

An internal FPGA fabric contract carries `id`, `major`, `minor`, optional
`description` and named unsigned 32-bit `constants`. It shares ABI identifier,
version and constant validation, but rejects host ABI `tag` and `interfaces`
fields. `validate` accepts fabric packages and `emit-verilog` emits guarded
constant includes using the existing naming rules. `emit-cpp` emits the same
constants for a fabric contract the runtime also reads, such as
[`fes.fabric.video.display-plane`](../packages/fabric/fes_fabric_video_display_plane.yaml).
`emit-go` emits the fabric's typed `uint32` constants for host consumers, using
the same YAML values without declaring a host ABI or capability bits.
`emit-c` accepts only fabric packages and emits standalone guarded C headers,
with no system includes. Constant names use the existing uppercase Verilog
macro naming rule; each value is an unsigned 32-bit hexadecimal literal such
as `#define FES_DE25_DDR_PROBE_IDENTITY 0x44323550U`. The include guard derives
from the package ID and major version, with a `_H` suffix. Duplicate normalized
macro names, including collisions with that guard, are rejected.
This path does not generate RTL modules, connections, constraints, or host
Go/C++ admission tables.

[`fabric/fes_fabric_de25_hps_mailbox.yaml`](../packages/fabric/fes_fabric_de25_hps_mailbox.yaml)
defines the standalone DE25-Nano HPS mailbox's diagnostic register constants.
Its peripheral offset is relative to the copied vendor GHRD subsystem, not
a Linux physical MMIO map or an activatable package interface.

[`fabric/fes_fabric_de25_ddr_probe.yaml`](../packages/fabric/fes_fabric_de25_ddr_probe.yaml)
defines the bounded read-only DDR diagnostic. [DE25 DDR](de25-ddr.md) describes
its descriptor, local drain status and separate translation/firewall gates.

[`fabric/fes_fabric_de25_scanout.yaml`](../packages/fabric/fes_fabric_de25_scanout.yaml)
defines the separate allocated-buffer scanout registers and frozen completion
snapshot. [DE25 scanout](de25-scanout.md) owns its slot, clock and drain contract.

[`fabric/fes_fabric_video_raster_rgb888.yaml`](../packages/fabric/fes_fabric_video_raster_rgb888.yaml)
defines `fes.fabric.video.raster-rgb888` 1.0. See
[timed video parts](video-parts.md) for bundled pixels/timing, CE-qualified
markers, HOLD and the fixed 720p mode bounds. The source/socket package marker
remains separate from operational GP capabilities and programming profiles.

## Static expansion package format 5

`schema/core-bundle-v5.json` describes the DE25 cold-start package. Its closed
restricted-ustar archive contains exactly `manifest.toml`, `core.rbf` and
`persona.rbf`, in that order; a directory contains the same three regular,
non-symlink files. Each RBF is independently bounded to 32 MiB. The full base
uses the ordinary payload table. A required `static_expansion` table binds the
default empty persona's filename, exact size and SHA256, its hardware ID
`0xc001a001`, the controller's nonzero 32-hex build ID, and four nonzero 64-hex
frozen-root identities: `root_qdb_sha256`, `interface_sha256`,
`clock_reset_sha256` and `pof0_hash`. Numbers are exact integers; floats and
booleans do not substitute for them. No ROM-map fields are accepted.

The target is exactly `de25_nano`, device `A5EB013BB23BE4SCS`, profile
`de25-linux-static-computer-v1`. This profile is not registered for activation
yet. Structural parsing never proves vendor payload compatibility, timing or
physical acceptance. An alternate expansion requires its own sealed binding
to this package and these frozen identities before structural runtime admission.

Package identity is SHA256 over `FES-CORE-PACKAGE-5\n`, followed by each of the
three exact member byte strings, in archive order, prefixed by its unsigned
64-bit little-endian length. Unlike CycloneV static composition, no payload bit
editing or monolithic RBF construction is implied. The default persona belongs
to the package so an empty selection also has a complete cold-start artifact.
`testdata/core-bundle-v5` is the shared Go/C++/Python structural corpus; its opaque
synthetic payloads must never be deployed.

## Declarative slot package format 6

Format 6 extends the closed two-member `.fcore` archive (`manifest.toml` and
`core.rbf`, no companion file) with optional `[media]` (`[[media.slots]]`) and
`[firmware]` (`[[firmware.slots]]`) tables (see ADR 0016). Format 5 remains
exclusively `static_expansion`. Both `de10_nano` and `de25_nano` targets are
admitted. No ROM-map or `static_expansion` fields are accepted on format 6, and
`media` / `firmware` are rejected on formats 2 through 5.

Package identity is lowercase SHA-256 of `FES-CORE-PACKAGE-6\n`, followed by
each exact member byte string (`manifest.toml`, then `core.rbf`), prefixed by
its unsigned 64-bit little-endian length.

- `[media]`: requires `slots` (1 through 8 tables). Each slot has required
  `id` (unique identifier), `kind` (`cartridge | disk | floppy | hard_disk | disc
  | cassette | romset`), `transport` (`rom-load | removable | block |
  mister-ioctl | mister-sd`), `target_index` (0..255), `required` (bool),
  `hot_swap` (bool), `writable` (bool), `min_bytes` (1..943718400), and
  `max_bytes` (`min_bytes`..943718400), plus optional `extensions` (1..32 unique
  strings matching `^\.[a-z0-9]{1,15}$`), `format` (identifier), and `icon`
  (identifier lookup key; no binary assets are embedded in `.fcore`).
- `[firmware]`: requires `slots` (1 through 8 tables). Each slot has required
  `id` (unique identifier), `required` (bool), `delivery` (`rom-link | rom-load
  | mister-ioctl | mister-neogeo-pack`), and `files` (1..8 tables), plus
  optional `when_extensions` (1..16 unique strings matching `^\.[a-z0-9]{1,15}$`)
  and `region_keyed` (bool). Each file has required `role` (unique identifier
  within its slot), `target_index` (0..255), and `sizes` (1..8 distinct integers
  each in `1..16777216`), plus optional `candidates` (1..8 unique clean
  basenames of 1..128 bytes without `/`, `\`, `..`, NUL, or control characters;
  required when a slot declares more than one file).

## Static partial expansion assets and composition

The Go expansion library reads an explicit format2 asset for the DE25 target
above. The existing two-file expansion archive contains canonical
`manifest.json` and opaque `cart.rbf`. Its target is `A5EB013BB23BE4SCS`, bus
`fes.expansion.zx81-bus` 2.0, map `fes.de25-zx81-bus.partial/1`, with no slot index
or CRAM boundary patch. The manifest retains the ordinary cart size/SHA256,
recipe/revision and exact shell package/build/base bindings. A required `partial`
object adds `control_build_id`, `hardware_id`, `root_qdb_sha256`,
`interface_sha256`, `clock_reset_sha256` and `pof0_hash`. The current controller
admits hardware IDs `0xc001a001` and `0xc002b002`. Payloads are 1 through 32 MiB;
they are not decoded as CycloneV frames. Format1 refuses this partial object.

The asset ID is SHA256 over `fes-expansion-v2\0` and the canonical manifest
bytes. The Go reader's field order is normative, including the leading partial
object; all unknown or duplicate fields fail canonical reconstruction. Its
partial object is copied before publishing an owned asset. This asset format
does not assert that a vendor payload actually implements its declared ID.
Producer validation and runtime identity checks remain separate requirements.

The cold composition ID hashes `fes-de25-static-composition-v1\0`, followed by
these NUL-separated strings in order: package ID, selected expansion ID (empty
for the packaged default), base SHA256, decimal base size, persona SHA256,
decimal persona size, controller build ID and decimal hardware ID. Digests are
lowercase hex and decimal integers have no leading zeroes. Selecting an asset
requires equality of package ID, guest build, base hash and every frozen-root
identity; an empty choice uses the sealed default persona. Both images remain
unchanged. `StaticCompositionID` also validates and hashes these exact receipt
fields for client/status checks; it does not admit payload bytes.

The static composition transport places canonical `static-composition.json`
first, followed by `package.tar` and optional `expansion.tar`; no linked RBF is
carried. Target staging and C++ admission independently validate the components.
The existing `load_composed_core` operation carries this two-image tuple instead
of the full-chip tuple. Only a selected expansion has `expansion_id` and
`expansion_path`; no `payload_path` is accepted. Active status echoes the same
shape under `composition`. Static load requires Stop/idle and a fresh base;
there is no live expansion command. The static programming profile remains
unregistered, the physical backend is unavailable, and normal library
production plus exact-artifact physical qualification remain required.

## programming_profiles

`packages/abi/fes_application.yaml` adds ABI `fes.application` 1.0, tag 3,
on `fes-gp-v1`. It uses generic emitters with the `FesApplication` prefix.
See [application I/O](application-io.md) for composable interface admission,
wire semantics and lifecycle. This adds one registry pair without changing
the legacy ABI definitions or the manifest schema.

Application audio `fes.audio.pcm-s16-stereo-48k` 1.0 is an additive required-when-
present interface using capability bit 4. It needs no manifest-schema change;
older runtimes reject its required declaration through normal registry admission.

Application HPS DDR `fes.memory.hps-ddr` 1.0 is capability bit 8. Its
`FesApplicationHpsDdr*` constants give the FPGA-owned DDR3 window and the
fpga2sdram `cfg_*` layout; `registers/cyclone_v/sdram.yaml` names the SDR
registers that mirror those inputs. See [application I/O](application-io.md).

Application session display `fes.video.session-display` 1.0 uses capability
bit 11 and the shared running-machine display layout. It is distinct from the
idle MENU capability at bit 9. The in-tree runtime consumer revision is
recorded in `testdata/oracles/fes-application-session-display.json`.

`packages/abi/fes_computer.yaml` defines ABI `fes.computer` through 1.1, tag 4, on
`fes-gp-v1`, with the `FesComputer` prefix. It carries USB HID key state,
controller ports, fixed audio and removable media units that transfer and eject
while execution runs. See [home-computer I/O](computer-io.md). It adds one
registry pair and no manifest-schema change. Version 1.1 adds identity index
16 for the upper capability word; 1.0 endpoints retain their exact identity.
The read-only `fes.media.pcxt-floppy` requires 1.1 and uses capability bit 20.

The optional registry extension `fes.media.blob-stream` 1.0 uses capability
bit 3 and opcodes 7..12. See [the stream wire contract](media-stream.md).
The development `fes.sms` package is format 3 from the OSS producer
`sources/misteross/scripts/build_fes_sms_oss.py`: keyboard, fixed 720p, and
PCM audio only. It does not declare blob or blob-stream. The SMS Quartus
oracle (`sources/misteross/scripts/build_fes_sms.py`) is a format-2 diagnostic
that still declares those media interfaces. [Core status](../../../docs/core-status.md)
matches the OSS producer. The base ABI and format-2 manifest schema remain
unchanged.

A programming-profile registry names the platform/device and approved
profile/ABI-major pairs. It remains descriptive: runtime owns each profile's
electrical setup, containment, reset ordering, and bridge release.

```yaml
kind: programming_profiles
id: de10_nano
platform: de10_nano
device: 5CSEBA6U23I7
profiles:
  - id: fes-gp-v1
    diagnostic_only: false
    abis:
      - id: fes.simple-game
        major: 1
      - id: fes.simple-computer
        major: 1
      - id: fes.application
        major: 1
      - id: fes.computer
        major: 1
  - id: development-contained-v1
    diagnostic_only: true
    abis: []
```

Profile IDs are unique. A normal profile contains one or more unique ABI-major
pairs; a diagnostic-only profile contains no pair. The DE10-Nano registry
contains `fes-gp-v1` paired with `fes.simple-game`, `fes.simple-computer`,
`fes.application` and `fes.computer`, each major 1.
`development-contained-v1` is explicitly diagnostic-only and has no ABI
fallback. MiSTer ABI packages are not activatable.

`emit-cpp` represents every row as `Generated<Platform>ProgrammingProfilePair` with
`profile`, `abi`, `major`, and `diagnostic_only`; a diagnostic row uses
`nullptr`, zero, and `true`. `emit-go` emits the equivalent
`ProgrammingProfilePair`. Runtime consumers combine a matching profile/ABI
major row with the ABI file's declared ABI minor and interfaces; they do not
duplicate mailbox constants or infer an unlisted pairing.

`testdata/fes-gp-v1/exchanges.json` is the source-independent FES GP v1
fixture: it records a field write followed by a toggle for all 16 identity
words, the required initial `identity-word-zero` exchange, toggle-back,
invalid opcode/index/argument replies, gameplay reset, and neutral buttons.
Its top-level `initial_request_toggle` starts one contiguous sequence, so each
exchange begins with the preceding final toggle and its GPI ACK equals the new
final toggle. Its `build_id` is synthetic
`00112233445566778899aabbccddeeff`; the identity words encode adjacent ID byte
pairs with the first byte low. It is a wire fixture, not hardware acceptance
evidence.

## Core persistence interfaces

The optional extension to the `fes.simple-game` registry keeps the base ABI and
transport at 1.0. A persistent Pong package declares both `fes.persistence.words`
1.0 (live capability bit 2) and `fes.pong.progress` 1.0 (bit 3) as required.
Exactly one registered layout accompanies the persistence transport. These bits
fit the 16-bit live identity word; existing volatile packages retain bits 0/1.

The generated constants describe data-control opcode 4 (index 0, arguments
freeze=0, begin=1, commit=2, resume=3), read opcode 5, write opcode 6, and info
opcode 7. Info indexes 0–3 report word count, layout tag, major and minor.
Pong tag 1 maps to `fes.pong.progress` 1.0 with exactly two words: paddle-speed
enum 0/1/2 and best rally (u16). The transfer bound is 256 words. Error 4 means
invalid state; existing invalid-opcode/index/argument errors remain 1/2/3.

Freeze requires released gameplay and latches a complete immutable snapshot
before ACK; repeated freeze retains it. Reads require frozen state. Begin clears
restore staging while gameplay reset is held. Writes populate indexed staging;
commit requires all words and valid values, atomically updates persistent data,
then closes staging while reset stays held. Invalid speed is rejected at commit.
Resume requires frozen state and releases it without gameplay reset. Invalid
requests do not modify state. Runtime owns timeout ambiguity and recovery;
these declarations do not execute physical operations.

`testdata/core-persistence-v1/records.json` defines canonical synthetic disk
records for `fes.pong`: ASCII `FESDATA1`, 32-byte SHA-256(core ID), four LE u16
values (layout-ID byte length, major, minor, word count), ASCII layout ID,
LE u16 payload words, then SHA-256 of all preceding bytes. No padding or trailing
bytes is allowed. IDs follow the existing at-most-96-byte grammar and word count
is 1–256, bounding the record at 688 bytes. Pong admits exactly its layout 1.0,
two words, and speed 0–2. The API revision is lowercase SHA-256 of the complete
record; a missing record uses the string `absent`. Its default payload is [1,0].
The storage namespace/path and atomic durability operations belong to consumers.

`testdata/core-persistence-v1/exchanges.json` extends the synthetic identity
sequence to capabilities 15 and covers data admission, staging, commit, freeze,
read and resume, including invalid requests. It leaves the original volatile
`fes-gp-v1` vectors unchanged. Regenerate with
`python3 scripts/core_persistence_fixtures.py`, or use `--check` to compare.
These fixtures establish byte contracts, not hardware acceptance.

`fes.computer` 1.1 registers `fes.persistence.words` 1.0 (bit 17) with the
same semantics on opcodes 24..27 and one layout, `fes.pc386.machine` 1.0
(bit 19, tag 3, 72 words). Its record is keyed by core ID and library game
ID: the `FESGAME1` envelope in [computer I/O](computer-io.md#persistence-words).
`testdata/core-persistence-v1/pc386-machine.json` holds its valid and
rejected vectors, from the same script.

Application menu display `fes.video.menu-display` 1.0 uses capability bit 9
and opcodes 18–21. It is an additive required-when-present interface; no
manifest schema or ABI-major change is needed. Fixed geometry, bounded slot
selection, coherent counters and drain/sequence semantics are defined in
[application I/O](application-io.md#menu-display-10). The golden menu fixture
is copied into RTL and runtime consumers by FES generation.

DE25 `packages/programming/de25_nano.yaml` pairs `de25-hps-first-v1` with
`fes.computer` major1 and `de25-linux-menu-v1` with `fes.application` major1
on `A5EB013BB23BE4SCS`. Runtime selects the board explicitly and restricts each
contract: BRAM computer1.0/video/HID/tape, or MENU application1.0 with fixed
video1.0, menu-display1.0 and `fes.fabric.de25-scanout`1.1. MENU uses kernel DMA
ABI3 and no `fes.memory.hps-ddr` declaration. Registry rows describe package
pairings; physical factory/kernel/lease admission and hardware acceptance are
separate.

`de25-linux-computer-v1` pairs the standard format2 `fes.zx81` base with
`fes.computer`1.0. Runtime requires fixed video, HID, controller ports, fixed
PCM48k, ZX81 tape, tape-write, session-display and shared display-plane1.0 plus
allocated `fes.fabric.de25-scanout`1.1. The kernel owns publication; GP controls
visibility. This profile grants neither `fes.memory.hps-ddr` nor general ROM/PR
composition admission. Source/runtime admission and exact-artifact hardware
acceptance remain separate.

The declared `de25-linux-static-computer-v1` programming pair uses `fes.computer`
1.0 with the exact standard ZX81 allocated-display contract and format5. The
runtime defaults this unfinished feature off. A qualification build explicitly
sets `ENABLE_DE25_STATIC=1`; native admission additionally requires the matched
kernel cold-start contract and an independently checked two-image composition.
The declaration alone neither enables a deployed image nor qualifies PR timing.

On DE10-Nano, `mister-megadrive-v1` pairs with the runtime's `fes.application`
1 adapter for the pinned 20260603 upstream RBF. Its package contract and
hardware checks belong to libmister-runtime.

The DE10-Nano `mister-gameboy-v1` profile pairs with the runtime's
`fes.application` 1 adapter for the pinned Game Boy 20260603 upstream RBF.
The adapter uses the profile's MiSTer bridge sequence and supports 32 KiB
DMG and CGB-only ROM-only cartridges and stream delivery for 64 KiB MBC1 battery
cartridges with 8 KiB RAM.

The DE10-Nano `mister-snes-v1` profile pairs with the runtime's
`fes.application` 1 adapter for the pinned SNES 20260823 upstream RBF. It
uses word-wide streaming for headerless NTSC LoROM and binds 8 KiB of
cartridge battery RAM to the library game and ROM digest.

The DE10-Nano `mister-nes-v1` profile pairs with the runtime's
`fes.application` 1 adapter for the pinned NES 20260823 upstream RBF.
The adapter streams NTSC iNES NROM and NES 2.0 MMC1 cartridge images.

The DE10-Nano `mister-pce-v1` profile pairs with `fes.application` 1.0
for the pinned TurboGrafx16 upstream RBF. The runtime supplies the
HuCard media stream, fixed video, stereo audio and standard gamepad.
