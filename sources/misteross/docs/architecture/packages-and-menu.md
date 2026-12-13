# Core Package Boundary, Shared Ownership, and Menu Display

Part of [Current build architecture](../architecture.md).

## Shared native kit client

`scripts/kit.py` is a thin operator client of FogCast's target lease and native
RBF upload APIs. It retains one in-memory lease during an interactive session,
renews every 20 seconds, streams regular RBF files with an explicit bounded
length (1 byte–32 MiB), and releases on exit. A development-RBF `CORE_TIMEOUT`
after programming keeps that lease so the operator can inspect a non-MiSTer
image before Stop. Stop follows FogCast's development reboot handshake when
the target reports `reboot_required`: it records `boot_id`, posts
`/v1/development/reboot`, and waits for a new boot ID and a free lease. A
successful reboot ends that lease because the target agent restarts. Release,
EOF, or Ctrl-C Stops first when a development image was loaded, so that
handshake runs instead of a raw release after a non-MiSTer bitstream. It stores
no credentials or lease database. FogCast remains authoritative for expiry,
takeover, serialization and cleanup; libmister-runtime performs the physical
transition. Experiment loads are in
[OSS place-and-route testing](../oss-pnr.md#loading). Described-core kit use is
the FES [kit sharing](../../../../docs/kit-sharing.md) lease, not a producer
step. Direct `make program` remains
a maintenance bypass outside this protection, and compilation never acquires a
lease.

## Core package boundary

`scripts/core_package.py` is the host inspector for format-2/3/4 package
directories and `.fcore` archives. Its public Python API is
`read_package(path: Path) -> CorePackage`,
`encode_manifest(fields: dict) -> bytes`, and
`package_identity(manifest: bytes, payload: bytes, rom_map: bytes | None = None) -> str`. `CorePackage` exposes
the original `manifest_bytes`, parsed `fields`, bounded `payload_bytes`, and
`package_id`. The inspector validates every manifest field and payload digest;
an unknown well-formed ABI remains inspectable. A format-2 directory has exactly two
regular non-symlink entries. Its archive is at most 33 MiB and is exactly two
canonical uncompressed POSIX ustar regular-file members, manifest first, with
zero member padding and exactly two final zero blocks. Alternate paths, links,
extensions, extra members, base-256 sizes and trailing bytes are rejected.

Format 3 adds an explicit required `[rom]` declaration and a third sealed member,
`rom-map.json`, after `core.rbf`, with an archive bound of 65 MiB. Other manifest
restrictions and canonical header rules remain the same. `CorePackage` exposes
optional `rom_map_bytes`, and `package_identity` accepts those exact bytes as an
optional third argument to select the format-3 domain. The inspector validates
map digest, size, exact JSON structure, integer coordinates, duplicate keys and
destinations, complete source coverage, and payload/source-size bindings. It
performs no FPGA frame decoding; the launch linker checks blank destinations.
The shared Go map reader validates each JSON word's syntax, then reads its 40
unsigned or null destinations in one forward pass before checking geometry.
The authoritative contract and fixture corpus live in mister-packages
`schema/core-bundle-v3.json`, `schema/rom-map-v1.json`, and
`testdata/core-bundle-v3`. ROM uploads cannot provide a map.

The exporter opts in through `export_package(..., rom_map=path,
rom_id="machine-rom", rom_role="firmware")`, which promotes a supplied format-2
manifest to format 3 with the map's declared source size and exact digest/length.
Alternatively supply an already encoded format-3 manifest and `rom_map=path`.
The CLI equivalents are `--rom-map`, `--rom-id`, and `--rom-role`. The map is
snapshotted, validated, sealed read-only and compared during reuse alongside the
manifest and RBF. Format-3 exporters are ZX81, SMS, SG-1000, Apple II, C64,
Spectrum and Atari ST. The factory Coleco and Coleco MegaCart development
producers export format 4. ROM-less producers export format 2.

Repository URI syntax uses the host-only vendored
`rfc3986-validator` 0.1.1 module from
`https://github.com/naimetti/rfc3986-validator`, followed by the manifest's
lowercase `https://` and no-literal-userinfo authority policy. The unchanged
vendored module is `scripts/rfc3986_validator.py`, SHA-256
`95fc6d48642f111952b25c040947765bccba669210c8c140b7ed9647fd7e470c`.
Its MIT terms are retained in `scripts/rfc3986_validator.LICENSE`, SHA-256
`94e53eb4b94a5d33a7e66b0abb143ee95f4ec96f36ea4c54794ae6a46e624f04`.
This adds no installed Python or target dependency. Manifest parsing and
pre-synthesis build-record encoding share the same validator.

`scripts/export_core_package.py` provides
`export_package(manifest: bytes, payload: Path, destination: Path) -> Path`.
The destination is a package-store directory. Export derives the package ID from
the exact manifest and payload bytes, then publishes the read-only directory,
matching `.fcore`, and external `.build-inputs.json` with no-replace atomic
renames. A pre-existing result is reused only after all three outputs and their
permissions are verified byte for byte. The old format-1 raw-core bundle
exporter and RBF selector have been retired.

Normal FES producers emit canonical functional build records with `format: 2`.
Records retain repository/revision/source-path provenance while the functional
identity excludes those three fields. It includes the guarded tracked source
closure (`source_roots`, `source_inputs`), recipe and ABI inputs, dependencies,
authenticated compiler identities and controlled execution digest. A docs-only
commit can reuse an artifact without rewriting its original manifest or record;
changed scripts, shared RTL or execution inputs change its functional identity.

The producer authenticates the exact tracked `sources/misteross` FES module,
uses controlled compiler execution, and rechecks source/tool inputs before
sealing. `encode_build_record` validates canonical evidence and `build_identity`
derives the manifest/RTL identity from the functional projection. Current
explicit Quartus/oracle and splash firmware records retain their separately
specified diagnostic schema; they are not an alternate normal product route.
Historical source-record verification checks original immutable provenance
without admitting arbitrary live standalone producer roots.

The FES factory/catalog recipe for `fes.ramtest` seals the OSS 100 MHz package
through `build_fes_ramtest.py`, which builds that one rate. Quartus remains an
oracle.

## Shared FPGA producer and RTL ownership

Build entrypoints remain per core: `scripts/build_fes_pong.py` and the
ZX81/Coleco/SMS/SG-1000 OSS producers own their recipes and package metadata.
`scripts/fes_build_common.py` owns authenticated tools, clean input checks,
controlled tool invocation and shared evidence primitives. Tool invocations
explicitly name their output directory. `scripts/fes_de10nano_evidence.py`
validates the fixed video/audio board profile with resource expectations supplied
by each producer; those policies are not universal core limits.

`cores/fes-common/rtl` owns the CPU wrapper and TV80 implementation used by
Coleco, SMS and SG-1000, their shared PLLs, RAMs, TMS9918 video path and legacy
simple-computer mailbox. Existing HDL module names remain unchanged. TV80 retains
its embedded MIT notices and pinned upstream attribution; other moved files
retain their original SPDX notices. Core-specific machines, reset ROMs, diagnostics,
and constraints remain in their existing directories. The old Coleco producer
selects the repository-level `toolchain.lock`. Registered Coleco, SMS and
SG-1000 producers select per-core locks. SMS and SG-1000 match the repository
lock and share its installs. Every lock pins Yosys `a4f4f071`, so Coleco
shares that Yosys install. Its nextpnr pin still has its own slot.
Per-core generated simple-computer headers remain checked against mister-packages;
consumers use their own generated include directory.

The original shared Z80 implementation lives in
`cores/fes-common/rtl/z80`. `fes_z80_nmos` uses the shared instruction engine
and original pin-cycle adapter; `fes_z80_fast` selects documented instructions
and a direct request/completion interface with timing-only cycles removed.
The [CPU contract](../../cores/fes-common/rtl/z80/README.md) describes public ports,
behavior references, undefined-encoding policy and qualification limits.
`make sim-fes-z80` exercises both variants and their independent ALU/bus tests.
The opt-in external-vector runner can also exercise the complete NMOS wrapper,
checking instruction T counts and ordered bus accesses against locked JSON
data; its software oracle and simplified strobe observations do not establish
physical-chip equivalence.
The contained `scripts/benchmark_fes_z80.py` diagnostic targets Cyclone V and
records routed timing from exact source/tool snapshots without producing an
RBF. Its optional `--require-target` timing gate fails if any selected seed
misses the requested clock, after preserving the reports.
SG-1000, ZX81 and the Spectrum models select the NMOS variant. Coleco and SMS retain TV80. The synthetic raw-pin replay self-test is included in
`make sim-fes-z80`; operator-supplied genuine-chip captures use the same
strict half-edge comparator. No physical-chip equivalence is inferred from
software vectors, synthetic waveforms or a timing-passing FPGA build.
Shared RTL and producer changes enter the conservative functional source closure.

The source closure includes the shared helper files and `cores/fes-common`.
Moving these files changes authenticated source paths and therefore changes v2
build identities even though the HDL bytes are unchanged. Old packages retain
their original manifests and source provenance; this organization does not confer
routed-RBF or hardware acceptance on newly built packages.

Simulation Makefile targets probe whether Verilator recognizes the optional
PROCASSINIT warning category before suppressing it. CPU simulations narrowly
suppress BLKSEQ for the existing TV80 implementation, consistent with SMS and
SG-1000; other warnings remain fatal.

Pong, ZX81, Coleco, SMS and SG-1000 board tops name their endpoint instance `gp_mailbox`
to avoid the SystemVerilog `mailbox` keyword collision in Verilator 5.032.
Module names and wiring remain unchanged. This input change also requires a
new artifact identity and qualification.

All normal command-line producers require identity 2 and the tracked FES module.
Synthesis-only diagnostics remain unsealed; Quartus oracle records retain their
separate evidence schema.

## Native menu display

`python3 scripts/sim_fes_menu.py` checks exact frame length, burst bounds,
stalls, pixel ordering, cancellation drain, switching and underflow recovery,
and the blitter's ops, faults and halt against the gfx reference.
The shared DDR wrapper owns port wiring and holds; menu scanout and the
blitter add no second bridge or memory reservation policy. The described menu
package is selected by the FES native image; exact image and kit acceptance are
tracked separately.

### Menu scanout diagnostics

`cores/fes-menu/` has fixed 1280×720p60 scanout with a bounded read-only
128-bit burst reader and a synchronous M10K FIFO. The DDR-free diagnostic
feeds this reader with a local pattern responder; the DDR diagnostic adopts
`fes_hps_ddr` port 0 at the pixel clock and uses the generated window base.
Both are diagnostics, without a GP menu identity or a described launch package.

`build-fes-menu-pattern` and `build-fes-menu-ddr` use the authenticated HIP
producer with GPU 0, closed functional inputs and separate output directories.
The DDR mode uses `cores/fes-menu/toolchain.lock` and its HIP compiler slot; its artifact gates
check layout constants in both netlists, fixed pixel timing and inactive
writes/unused ports. Neither producer programs hardware or changes image inputs.
The runtime presenter and exact DDR scanout acceptance remain later work.

### Described menu display producer

`build-fes-menu-package` produces separate format-2 `fes.menu` 1.0.0 firmware
with required fixed video, HPS DDR, `fes.video.menu-display` 1.0 and
`fes.video.menu-blitter` 1.1, no playable system identity. FES now selects it
as the native image's idle display. It selects `cores/fes-menu/toolchain.lock`
and authenticates the congestion-fixed nextpnr pin. The producer uses shared
board/electrical/provenance helpers; GP is required explicitly for this package
while diagnostics retain their no-GP gate. Its only DSP cells are exactly the
blitter's eight unsigned `MISTRAL_MUL9X9` products, in both netlists and the
timing report; wider multipliers are forbidden, and the diagnostics allow no
DSP. DDR layout and per-port write checks
remain mandatory in both netlists: only port 1, the blitter's destination
port, may write. Port 0 and port 2 commands have their write bit tied low,
and write FIFOs 0, 1 and 3 and ports 3 to 5 are tied low. The diagnostics
still require every write and ports 1 to 5 tied low. The package routes a
first-pass pixel-clock ladder with seed 5 first, followed by 1, 2, 3, 4, 6, 7,
8.

The optional shared GP hook delegates menu requests to `fes_menu_control` and
MenuBlit requests to `fes_menu_blit_control` in the same pixel-clock domain.
Configuration selects fixed slots; sequence ACK means pending acceptance and
completion is separately readable. `fes_menu_blitter` runs command lists from
the window into a slot: it reads and writes destinations on port 1, so a blend
reads what earlier commands wrote, and reads commands and textures on port 2.
Quiesce halts the blitter at a row boundary, and its ACK waits for scanout and
both blitter ports to drain before execution hold. Runtime buffer
transport/admission and exact-artifact menu acceptance are not established by
source simulations.

DE25 ZX81-HPS fabric1.1 returns board-owned HDMI readiness at offset24.
The generated PD component1.1 connects the wrapper completion output back to
the control endpoint. A pixel-domain qualification and control-domain two-flop
crossing expose one bit, without extending Linux I2C ownership. Digital board
and endpoint tests cover this boundary; no new timing or physical acceptance
is implied by the source change.

The DE25 canonical ZX81 producer selects the standard shared computer core,
allocated session display and fixed audio under `de25-linux-computer-v1`.
It builds the ZX81 family as four models (`--model zx81|zx80|ts1000|ts1500`,
packages `fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`). A model changes only
the `zx81_model.vh` define in the QSF and the open ROM in the MIF (the 4 KiB ZX80
ROM, or the ZX81 ROM for the other three); `verify_standard_board` refuses a QSF
whose define differs from the recorded model. The ZX80 package has no tape write.
Its full captured closure feeds functional identity before generation. The board-local
`producers/` and `package/` Python modules also enter that closure, including the
common timing/authentication helpers and static producer; helper-only edits change
the functional identity. Unrelated diagnostic scripts and simulations remain outside
these roots. The same generated component/topology and staged-source verifier runs before and after
compilation, retaining reset/FIFO, firmware, clock and endpoint checks.
Compile-only preserves raw findings without export. Package export needs fresh
fitted input/output-reference review and an independently identical RBF. The
stock HDMI reference covers30 outputs. The internal16K profile can also select
the explicit two-clock stock-reference review for HDMI_SCLK and HDMI_LRCLK;
fitted checks, independent RBF identity and native acceptance remain required.
That review does not cover the experimental live-PCM PR profile. Source selection establishes
neither native hardware nor full normal-kit acceptance. Reduced BRAM RTL remains
in the separate diagnostic board lane.

The experimental standard ZX81 PR profile retains live PCM. Its recipe
identifies all six control synchronizer registers before fitting and requests
100 million transitions per second at each of the three heads. The all-corner
physical audit checks exclusive interstage connectivity, explicit identification,
two-stage MTBF inclusion and the actual reported rate; defaults fail the audit.
This profile remains separate from internal16K package and HDMI exceptions.

Static package export selects the separately approved
`de25-static-stock-reference-v2` policy. Its fixed implementation and topology
bindings cover only the standard base with empty/16K personas at the reviewed
placement/routing regions. Each fresh fit retains all 88 raw rules and numerical
timing checks, and collects the exact stock video/audio settings, HDMI input
synchronizers, live I2S paths and paired direct reset/enable coverage. New
findings, changed sources or consumers, missing endpoints, waivers and negative
timing refuse export. This accepts a stock-reference engineering basis, not
independently derived PCB timing or physical partial-reconfiguration acceptance.
Compile-only keeps its raw failures and cannot borrow these receipts.
Reset consumer membership uses the reviewed logical registers after recognising
only Quartus's `~DUPLICATE` register-copy suffix. Every physical copy still needs
its own paired recovery/removal path at every corner. The original transport
`first_seen` enable is required; only the existing PR-controller `first_seen`
is additionally permitted, including fitted copies of either. Every physical
enable needs full paired setup/hold coverage, and its complete inventory must
match the raw DA enable quantity exactly. The raw DA reset-load quantity is
retained separately from the complete physical reset inventory and never
substitutes for path coverage. Earlier v1 receipts do not admit v2 exports.
The collector selects physical enable pins by their full names because the
compatibility query may also return a fitted duplicate. Correct collection
does not admit any logical consumer beyond the two specifically reviewed names.

`boards/de25nano/producers/export_static_persona.py --producer /absolute/qualified-build
--package /absolute/package.fcore --output /absolute/expansions` exports the
selected `zx81_ram16k` persona; `--persona zx81_empty` selects the empty image.
It requires the completed package producer's signoff and repeat projects,
rechecks their source/output seals, all three whole-board timing reports and
independent base/persona RBF equality, then binds the exact format5 package and
its primary fitted root. Compile-only candidates and raw findings are refused.
The two-member format2 `.tar` uses the existing expansion reader's canonical
manifest and immutable payload bytes. Its sidecar retains the exporter source
closure and both fits' timing evidence. Missing or mismatched static-review
receipts block publication. This build-host command programs no hardware; target-side
composition continues through the existing Go reader and two-image plan.
The format5 package declares optional `fes.expansion.zx81-bus` 2.0 so the host
can validate and import either persona through the normal expansion API.
