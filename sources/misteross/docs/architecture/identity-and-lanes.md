# Functional Input Identity, Build Lanes, and Scaffolds

Part of [Current build architecture](../architecture.md).

## Functional input identity

Pong, ZX81, Coleco, SMS and SG-1000 use functional
identity 2 exclusively. Both Python and CLI entrypoints default to 2 and reject
other identity versions. Native oracle/diagnostic records without the design-v1
policy retain their legacy identity semantics. Normal source-closed producers
and board firmware use design-v1 while retaining record format 2. pc386,
fes.pcxt-dos and managed DE25 Dreamcast use design-v2 (below). Design-input
changes receive new embedded IDs; packaging/toolchain-only changes retain the
design ID. Existing artifacts and caches are never relabelled or deleted.
ZX81, SMS, SG-1000, Apple II, C64, Spectrum and Atari ST use format 3 to seal
one ROM map. The factory Coleco package and its MegaCart development producer
use format 4 for two ordered ROM sources and one sealed map. ROM-less producers
keep format 2.
The DE10 pc386 package carries an optional format-2 `source` table for its
FES AT and Super VGA BIOS. The notice identifies the build's exact source
revision, links the full licence texts, and includes the required third-party
notices within the runtime's 16 KiB JSON-escaped limit. It is part of the
package identity, so a package with a changed notice needs its own seal and
applicable exact-artifact hardware acceptance.
The external `build-inputs.json` record is format 2. New source-closed producers
set `parameters.identity_policy = "design-v1"` and record three validated full
SHA256 digests under `identities`:

- `design` binds the ABI, design source inputs, producer recipe, explicit P&R
  choices and synthesis/design parameters. Its first 32 hex characters are
  the embedded `BUILD_ID` and its full digest indexes reusable artifacts.
- `toolchain` binds authenticated tool versions, controlled execution,
  compiler locks, toolchain helpers and backend selection. Drift is advisory
  for an existing design; deliberately rebuilding adopts the selected tools.
- `record` hashes canonical record bytes before adding the derived
  `identities` object. It includes the entire source closure, packaging code,
  repository/revision and all execution/recording data. The SHA256 of the final
  record bytes remains a separate receipt integrity check.

`scripts/input_identity.py` is the shared projection implementation for both
board exporters and the parent cache. Its versioned exception lists classify
only audited packaging/record modules and tool authentication/execution modules;
unknown files and parameters remain design inputs. Producer scripts, shared
build helpers, ROM/layout generators, constraints and firmware remain in the
design closure. Packaging exceptions cover the codecs/exporters, URI and Git
provenance helpers, closure enumeration and identity recording. Toolchain
exceptions cover bootstrap/lock parsing/cache installation, controlled execution,
read-audit wrappers, Quartus tool location and `toolchain.lock`/`quartus.lock`.
This is a module-boundary audit, not an automatic semantic classification of
arbitrary future Python edits. A helper that starts generating design inputs
must move into the design class. Native compiler read auditing rejects reads
of excluded packaging or toolchain source files; all existing Markdown and
source-closure checks still apply. Python recording code may read those files
to bind their exact bytes into provenance.

design-v1 is frozen. design-v2 (#1984) keeps every v1 role and adds two roles
whose files leave the design projection but stay in `source_inputs`, so the
`record` identity still binds them. Files with the `evidence` role also get
their own `identities.evidence` digest. Three producers write design-v2:

- **pc386.** `evidence` covers the i386 oracle, the lockstep suite and the
  lockstep runners. `firmware-generator` covers the firmware recipe and
  `firmware.lock`, whose output digests the record's `firmware` parameter
  must carry. An evidence-only change allows reuse of a sealed package only
  after a fresh full lockstep.
- **fes.pcxt-dos (#2096).** `PCXT_EVIDENCE_INPUTS` covers the files under
  `cores/fes-pcxt/sim` that only Verilator consumes: `cpu.vlt`,
  `chipset.vlt`, the testbench C++ and the testbench tops. A measured
  classification found none of them read by the seal's Yosys run, its
  input-generating Python or its proofs
  ([record](../../../../docs/validation/2026-11-22-pcxt-sim-evidence/README.md)).
  `sim_fes_pcxt.py`, the `.S` programs and the BIOS and FreeDOS locks stay
  design, because the seal runs or reads them. A new file of the evidence
  kinds under `cores/fes-pcxt/sim` joins the set in the same commit; a test
  enforces this. After an evidence-only change there, the sealed package may
  be reused once the pcxt sim targets pass in CI on the new configuration
  (Deano, 22 Nov 2026). CI runs the full pcxt suite, `sim-fes-pcxt-dos`
  included, in place of the smoke tier on any change under
  `cores/fes-pcxt/sim` (`FULL_TIER_INPUTS` in `scripts/ci_simulations.py`).

- **Managed DE25 Dreamcast.** Its sidecar Python and Tcl review files are
  packaging inputs. They inspect a completed fit without supplying compiler
  source or constraints. Review-only changes change the full source record
  and fitted proof receipt but not the embedded design ID. The managed
  package producer still requires fresh fitted reports and full admission.

The v2 sets are append-only literals and never take a path that a sealed v2
record holds. A v1-to-v2 move changes the design ID once and takes a normal
reseal.

Producers bind only the helpers they import. The DE25 producers get
`tree_digest` from `scripts/quartus_tools.py`, a toolchain input, and do not
bind the PC/XT producer. A PC/XT producer edit therefore moves no DE25
identity (#2096).

The full original closure remains recorded and is verified against Git history
on every cache hit. Packaging edits therefore change recording provenance
without requiring a rebuild. They reuse an original sealed package, rather
than relabelling its manifest or sidecar. Recording location and provenance do
not enter the design/toolchain projections or the manifest's toolchain label.
The exporter retains the original primary sidecar and writes additional
`<package-id>.<record-digest>.build-inputs.json` attestations independently.
The cache indexes the design and stores each immutable record separately by
its digest, containing the unchanged content-addressed package. Thus identical
package bytes can have multiple valid records without a provenance collision.
Package wire formats and artifact keys are unchanged by recording metadata.
Exact-shell composition continues to bind the package ID and payload SHA256 as
well as BUILD_ID; a shared design ID does not make different routed artifacts
interchangeable. Video-part cache keys bind the exact package and the part's
design inputs. A complete sealed pair reuses its original toolchain and recipe
provenance without authenticating a newly selected compiler. Its retained
shell proof is checked against a sealed snapshot of every original proof file;
part source history, archive hashes, timing, clock ownership and CRAM containment
are still validated on reuse. Missing or changed proof files fail closed. A
missing part still requires authenticated tools and the ordinary frozen-shell
validation/build path. Source changes invalidate the part key. Runtime identity checks still correlate the loaded core with
its selected manifest.

A design-only selection request captures committed inputs and current lock pins
before authenticating or installing any compiler. It is explicitly marked
`parameters.selection_only = true`; both exporters, package inspection and
cache publication reject such a request as build evidence. A cache hit keeps
its original authenticated execution, with built-with and currently-selected
pins in the selection provenance receipt. A miss authenticates tools, checks
the design key again, builds, and runs the normal timing/seal gates. A forced
build must select its exact new execution record and cannot fall back to an
older toolchain's artifact. Different outcomes claiming the same design and
toolchain identity fail closed. Nightly paired checks require equal execution
identities and normalize only manifest Git provenance; they still compare RBF,
ROM map and all other manifest bytes.

`python3 tools/identity.py /absolute/build-inputs.json` reports the identities.
Add `--source /absolute/committed/sources/misteross --core fes.zx81` (and
`--board de25-nano` when needed) to report built-with versus currently selected
pins without a compiler or build. Alternatively `--current /absolute/record`
compares two captured records. A source-only report explicitly marks execution
comparison unavailable: it does not pretend to authenticate installed tools.

Historical format-1 and format-2 records retain their original identities and
validation. Cache entries with separated identities use a namespace named
for their policy (`design-v1/`, `design-v2/`);
legacy entries are never relabelled or used as migrated builds. Each newly
built design therefore needs one migration build with its new embedded ID,
normal timing/seal checks and applicable hardware acceptance (or the existing
measured D12 exception). A packaging-only change after migration needs none of
that when the original sealed artifact is reused. A new toolchain merely
being available is advisory; a committed pin bump is still deliberate adoption
and must force-build every affected core before merge. No timing, seal or HIL
gate is relaxed by the identity split.

The package exporter and inspector also recognize format 4 with two ordered ROM
requirements and one sealed map. The factory Coleco recipe selects
`scripts/build_fes_coleco_socket_v2.py` with native video; it requires an exact
8 KiB `coleco-bios` and 16 KiB `coleco-cart`. The Coleco MegaCart development
producer (`scripts/build_fes_coleco_megacart.py`) also emits format 4. Which
format a new core uses, and when an older format is retired, is
[core alignment](../../../../docs/core-alignment.md).

Record 2 keeps repository/revision and `source_path` as original build provenance.
The full source closure includes packaging and toolchain inputs even where
they do not contribute to a design-v1 embedded ID. For producers without an audited manifest entry, it
includes every tracked regular file under `scripts/` and the owning core/board
modules of each declared input, including shared RTL, root or core compiler locks,
the recipe/ABI digests, authenticated
tool identities, routing options and controlled execution identity. This is a
conservative module closure: unrelated root documentation does not invalidate
it, but another producer helper under `scripts/` does in the broad fallback.
New records set `parameters.source_closure_policy = "compiler-markdown-v1"`.
This policy excludes tracked non-executable `.md`/`.markdown` files, including
new documentation, while retaining executable Markdown and every other file
regardless of a `docs/` directory name. Recipe, ABI and explicit producer inputs
must remain in the closure; declaring an excluded Markdown input fails closed.
Both working-tree and historical Git-object validation apply the recorded
policy. Existing format-1 and format-2 records without that parameter retain
their original semantics, including documentation in declared roots.

Factory producers, including RISC-V, select committed per-producer roots from
`scripts/source_closures.json`, setting `parameters.source_closure_mode` to
`audited-v1`. Their provenance closure covers the declared import, HDL, recipe,
ABI and toolchain-lock inputs rather than the entire scripts and shared-core trees.
Python and traced compiler reads and directory listings enforce these roots;
an uncovered source access fails the build. Other producers retain the broad
roots. RISC-V's closure includes its firmware, CPU, board constraints and tool
helpers while excluding unrelated DE25 producers; the canonical record retains
its 64 KiB limit. The operator workflow and nightly broad-rebuild comparison are in the
FES [core-key guide](../../../../docs/core-key-narrowing.md).

The functional producers trace synthesis and each route attempt with
`/usr/bin/strace --kill-on-exit -ff -yy`. The tracer and its libraries enter
execution identity. Traces are bounded to 128 MiB per process and 256 MiB
per invocation, including child compilers; exceeding either bound cancels the
private process group. Successful source Markdown opens for reading (including
O_PATH) fail before sealing; output-only writes are distinguished. Trace size,
completion, pathname decoding and unsupported open mechanisms fail closed.
A forbidden read is fatal across placement search. A timed-out compiler group
is terminated; only a complete, valid and benign audit retains the existing
seed-timeout fallback. Ordinary parent Python `open`/`Path` reads are guarded
inside functional build/record contexts, including search worker threads; the
guard is inactive afterward. Support bytes explicitly hashed into execution
evidence are read through a narrow capture helper. This is not an adversarial
sandbox for native extensions or raw system calls. Successful-open tracing
also does not prove that arbitrary future code ignores Markdown metadata or
failed-open results; producer changes that depend on documentation in those
ways must revise the policy before reuse is qualified.

Root docs and unrelated UI files remain outside the source closure. Export
repeats closure enumeration and rejects missing, untracked, symlink or changed
functional inputs.
The producer requires a clean committed module before and after building.
Live producers require the exact tracked `sources/misteross` module.
Historical record readers preserve original source paths. The revision and origin remain those of
the real root commit, not a synthetic child commit. Export resolves that module
below the Git root and scopes source cleanliness to it; unrelated sibling work
is preserved. Module relocation alone does not enter the functional projection.

The functional lane supplies an explicit environment to synthesis and routing,
using an empty private home instead of user configuration and omitting ambient
loader, Yosys and GPU overrides. It preserves only the GPU routing variables
set by an outer `gpu-run` (`FES_GPU_IDS`, its visibility mask, `GPU_RUN_DEVICE`,
`GPU_RUN_EXPECTED_DEVICE` and `NEXTPNR_REQUIRE_GPU`) and includes them in the
functional input digest when that outer lease is already active. Producers run
outside `gpu-run`, so a normal seal does not see a grant. The sealed execution
record sets `gpu_device` and `gpu_selection` to `lease`: gpu-run chooses any
free GPU while nextpnr routes, after the record is sealed. The requested
`--gpu-device` index is not that device and is not part of the digest.
GPU selection remains execution provenance and does not enter a design-v1
`BUILD_ID`. The canonical execution record keeps the lease unbound rather than
capturing transient scheduler state; the actual grant is retained in route logs.
Historical combined-key records retain their original hashing semantics.
HIP and CUDA routes match each other and the CPU reference, so the bitstream
does not depend on which physical GPU was granted. The route log line
`FES-GPU-GRANT <id>` names the physical GPU that routed. SMS `build-summary.json`
copies that grant, and the requested index, onto `route`; slot-card summaries
copy them onto `gpu`. Neither copy enters `BUILD_ID`. The record also includes
KFD topology, kernel, executable bytes (including the Yosys ABC9 helper
`yosys-abc`), dynamic-library bytes and installed tool support data. Missing
ABC or required Intel ALM support files reject the functional lane.
Only a single routing device is supported in this lane; use
`--identity-version 2 --gpu-devices 0` for Coleco/ZX81, optionally with
`--best-fmax`, or `--identity-version 2 --gpu-device 0` for Pong/SMS/SG-1000. Those
flags size or label the request. They do not pin the lease. Execution
inputs are rechecked before sealing and their full description is retained in
`build-summary.json`; the canonical record includes their digest. Installation
paths remain in toolchain and recording identity. Relocation can reuse an
existing sealed design, but a new execution inherits no hardware qualification. This is an input identity, not a promise
of identical placement bytes across runs. Authentication probes remain the
existing toolchain checks; actual compiler invocations use the controlled env.

A same-input later commit may have the same embedded ID but different original
provenance and package ID. This producer does not relabel existing manifests or
implement parent cache reuse. FES must separately authenticate the original
artifact against its original source and publish a current selection receipt
before reusing it. `verify_record_source_at_revision(root, record)` reads the
recorded commit's exact module closure from Git objects without changing HEAD,
the index or working files; absent history and altered member sets fail closed.
It does not substitute for current tool authentication or payload verification.
FES recording provenance continues to distinguish
commits until that coordinated change lands. No new hardware acceptance is
claimed by these host-side identity and exporter tests.

## Per-core place-and-route recipes

Each registered core in `config/core-recipes.toml` owns a `[recipes.pnr]`
table and a `cores/<core>/toolchain.lock`, and each lock pins its own
nextpnr. Before a producer records its recipe or routes, `scripts/pnr_recipe.py`
reads the authenticated binary's `--help` and matches the complete sorted CLI
option-name set to a reviewed schema. The 96-option set has 56 recipe flags,
the 105-option set has 65, and Coleco's current 107-option set has 67. Their
source declarations are in `common/kernel/command.cc` and `mistral/main.cc`.
Schema lookup uses the option
set, so a moving PR head remains eligible when its option set is unchanged.
The no-Python/no-GUI build also accepts each classified set with exactly these
eight options absent: `gui`, `gui_no_aa`, `on_failure`, `post_route`, `pre_pack`,
`pre_place`, `pre_route` and `run`. Any other added or missing CLI option,
including a partial omission of those eight, fails closed with the difference
listed.

The nine options added after `9128800f` are classified once in the shared
recipe defaults: placement and signed-DSP packing switches default off,
`gpu-required` is a guard switch, the critical-cohort repair budget defaults
to zero, its report and generic settings are inputs, and its calibration and
router profile paths are outputs. Per-core flags may override these defaults;
only values that differ from the selected compiler defaults reach argv. These
schema matches permit recipe validation; they do not qualify route results
from a newer pin.

The 107-option schema adds `phase-related-harmonic-clocks` and
`mistral-ff-reset-reference`, both explicitly defaulting off. The former enables
phase-related harmonic clock analysis; the latter enables the bounded FF reset
recovery reference. Neither option is sent for Coleco's default recipe.

To register a nextpnr pin, compare the exact candidate commit with a classified
ancestor. Compare `--help` from the candidate binary and audit option
declarations in `common/kernel/command.cc` and `mistral/main.cc`, following
settings into the architecture sources where needed. Do not infer the schema
from a lock rationale or a pull-request title. Reuse a schema only when that
audit confirms the option set and defaults are unchanged. Otherwise add a
source-option-set schema and shared defaults, update the option type groups and
any value constraints, and add per-core overrides only when a producer needs
nondefault values. In `tests/test_pnr_recipes.py`, record the canonical JSON
SHA256 in `FLAGS_SHA256` and add a temporary-lock regression showing that a
candidate with the same option set accepts the schema and defaults do not
change effective argv. Keep the extra/missing-option rejection tests. From
`sources/misteross`, run:

```sh
python3 -m unittest discover -s tests -p test_pnr_recipes.py
```

The `0a253257` schema review is recorded in the
[upstream source comparison](https://github.com/DeanoC/nextpnr/compare/552ba2464a8fce6ef0bc66189ef6d9f5b732ef3b...0a253257eadd8a7877b881ab1f940cbd9739c1be).

Each lock resolves to the shared installs of the tools it pins. Menu and ZX81 pin
nextpnr `1eecf877` (ZX81 fes#936; Menu moved when its blitter took DSP
multipliers), Pong's lock pins `552ba246` (fes#887), RISC-V's `8f453ebc`
(fes#945), and Coleco's pins Yosys `a4f4f071` with nextpnr `bec82e36`
(current main includes #296 and #299, retaining #289, #290, #292); each
of those nextpnr pins is its own install. Apple II, Atari ST (fes#910) and C64 pin nextpnr
`5fe55f3d` for nextpnr #276's F0/F1 boundary `$ROUTETHRU` map. Spectrum pins
nextpnr main `bd7a1c0d`, which contains #276 as merged and keeps that map, in
its own slot. Coleco keeps the F0/F1 map on `bec82e36`. The Apple II and C64
locks are byte copies of each other and share one slot; the other seven
per-core locks that differ from `toolchain.lock` each have their own. The
Atari ST video-part producer
authenticates the ST lock and validates the same map. The Coleco development
shell remains on `9128800f` and validates its C/D map. The other three
per-core locks remain byte copies of `toolchain.lock` on nextpnr `9128800f`,
so those cores share that slot.
Placement seeds and weights, clock checks, routing mode, GPU binding,
timeouts, thread count, timing-failure policy, option defaults and the
controlled environment are recorded with that core's recipe. Registered
producer constants are read from this table.

`scripts/pnr_recipe.py` builds the complete nextpnr argv and validates the
producer's controlled environment. `search_placer_qor.py` uses it for every
registered search route. A producer's
seed, weight, clock, timeout or raw extra argument must be listed in its
recipe. Candidate evidence carries the argv, environment, recipe digest and
authenticated toolchain slot. The producer-argv regression test pins the
effective command and option coverage without invoking the physical router.
When a producer runs under `gpu-run`, it retains the wrapper's visibility mask
and maps an explicit physical `--gpu-device` selection to `GPU_RUN_DEVICE`, the
logical index visible inside that mask. Multi-device searches use one worker
for the leased view; runs outside `gpu-run` keep their configured indices.

An active `gpu-run` lease adds only its complete marker set and the one
visibility mask for the recipe backend. The physical ID list and mask must
match, the logical device marker and expected device must be coherent, and
the requested nextpnr device must be within the lease. Incomplete or
inconsistent lease values fail; ambient GPU masks without a lease remain
forbidden. For HIP, a render-node path must match the first leased ID's KFD
mapping. If KFD cannot map that ID, only the exact `amd:<id>` fallback marker
is accepted; an unmapped render-node path fails closed. The accepted lease
values remain part of the functional execution identity.

This binds host build behavior to the selected recipe. It is not route timing
qualification or hardware acceptance; those remain separate evidence gates.

Each GPU-routed `nextpnr-mistral` invocation acquires one lease through the
repository's `scripts/gpu-run`; synthesis, producer loops and non-GPU tools run
outside that lease. The producer does not set `GPU_LEASE_IDS` or a vendor
visibility mask. gpu-run picks a free GPU from the host inventory, or from a
box-level `GPU_LEASE_IDS` override, and passes it through `FES_GPU_IDS` and
`GPU_RUN_DEVICE`. The dispatcher is `scripts/nextpnr_lease.py`, run with
`python -I`. It imports only the standard library, so an audited route reads
only that file from the source tree, and every audited source closure lists
it. For a whole-route lease the dispatcher passes `GPU_RUN_DEVICE` to nextpnr
after gpu-run applies its visibility mask, and prints `FES-GPU-GRANT` with
the physical id from `FES_GPU_IDS`. A phase-lease dispatcher prints the same
line for each broker `GRANT`. That line is the device that routed. Producers must run outside an outer
gpu-run so a lease cannot span synthesis or multiple routes. The dispatcher
starts its route timer after the lease is granted, while the producer's audited
deadline bounds queue wait plus route time and cancels the full process group
on expiry. Search workers still use their producer concurrency limits, and
each worker releases its GPU before starting another route.

When the selected `nextpnr-mistral` binary reads `GPU_LEASE_FD` (the
DeanoC/nextpnr#224 client), the producer runs it under `gpu-run --phase-lease`
instead. nextpnr then starts in a job slot with no GPU and asks gpu-run for
one GPU, whichever is free, only for each GPU routing phase; packing, placement,
timing analysis and bitstream writing hold no GPU. There is no visibility mask,
so `--gpu-device` keeps the physical id from the broker grant, which the
`FES-GPU-GRANT` line records. The dispatcher relays the lease socket
and pauses the route budget while a GPU request waits, and the producer sets no
outer deadline, so queue time never counts toward the route timeout. Any other
nextpnr binary keeps the per-invocation lease above.

## Build lanes

### Composable application endpoint

`cores/fes-common/rtl/fes_application_gp.v` implements the new
`fes.application` 1.0 mailbox (ABI tag 3). It preserves the existing GPO/GPI
framing but does not present a keyboard or Pong-specific persistence service.
Its checked-in `generated/fes_application.vh` and `generated/exchanges.json`
are unedited mister-packages outputs. Existing simple-game and simple-computer
packages keep their own ABI and behavior.

Video is mandatory for application v1. Parameters `ENABLE_GAMEPAD` and
`ENABLE_MEDIA` independently enable the eight-button, single-controller
gamepad and 1–16384-byte blob endpoints. Absent endpoint opcodes reject with
invalid-opcode. Optional `ENABLE_MEDIA_STREAM=1` requires `ENABLE_MEDIA=1`
and implements blob-stream 1.0 with a 32 KiB endpoint limit and IEEE CRC32.
Default applications still reject stream opcodes. Stream-enabled applications
receive fifteen-bit `media_write_addr` and sixteen-bit `media_size`; default
widths remain fourteen and fifteen bits. Accepted byte pairs still target address
and address+1, low byte first, including odd starting addresses. Successful
mutations return zero.

`ENABLE_CONTROLLER_PORTS` instead enables `fes.gamepad.ports` 1.0: exactly
two eight-button logical ports, mutually exclusive with `ENABLE_GAMEPAD`.
`ENABLE_KEYPAD_PORTS` additionally enables `fes.keypad.ports` 1.0 and requires
controller ports. Opcodes 13/14 publish full active-high button/keypad states
at index 0 or 1. Keypad bits 0..11 mean 0..9, *, #. Invalid ports, reserved bits
and absent interfaces reject without state changes. HOLD clears both ports.
`controller_buttons[7:0]` / `[15:8]` and `controller_keypad[11:0]` / `[23:12]`
carry player 1 / player 2 in the endpoint clock domain. Reuse these vectors
directly in custom applications; adapt button semantics only at the core edge.
Zero states release a disconnected input source; hardware does not track devices.

The endpoint starts held in reset with neutral buttons. Media BEGIN requires
held execution and no open transfer, clears readiness and starts replacement.
Pair writes are low byte first; the tail command accepts only the final odd
byte. HOLD neutralizes buttons and preserves staged or committed media.
RELEASE rejects until any required media has committed completely. Buttons
and identity requests may interleave with the transfer without altering its
state. The endpoint emits accepted byte writes at `media_write_addr`, with
`media_write_enable[0]` for the low byte and `[1]` for the following high byte;
applications own their storage. There is no implicit 16 KiB RAM allocation.
The first three bytes are also cached for small asset consumers and cleared
at each BEGIN. A consumer must honor execution hold/readiness while storage
contains an incomplete replacement.

`cores/fes-common/rtl/fes_video_720p.v` provides the proven fixed 1650×750
raster and centered 3× 320×240 image mapping derived from the Pong shell.
Pong uses this video module; its legacy mailbox remains separate.

`fes.ramtest` is a separate utility on the same mailbox with fixed 720p, the
gamepad and `fes.memory.hps-ddr` 1.0. Its SDRAM channel first runs a bounded
byte-preservation preflight with retained BE/payload/readback failures; only
a passing preflight releases the six full-span patterns. The addon shares chip
DQML/DQMH with row-address pins A11/A12; the controller keeps the full row for
ACTIVATE and drives masks on those pins during column setup and WRITE.
Simulations use that physical wiring, including high rows. After execution
release it tests the SDRAM addon and all three HPS DDR ports at the 100 MHz
memory clock. The DDR ports scan the whole core window `0x30000000-0x3fffffff`
together with seven patterns and report errors, failing bits and MB/s per port.
The SDRAM clock pin is the inverted DDR output used by MiSTer controllers.
Every SDRAM register is in its IO cell on both flows: the command, address
and mask output registers, and each DQ pin's input, output and output-enable
registers. The tester's own `sdram-pads.qsf` asks for the DQ and DQM ones,
after the `constraints.qsf` pin file that PC/XT shares. The read sample time
comes from timing analysis of those pins
(`docs/validation/2026-11-30-fes-sdram-pad-capture`).
`make build-fes-ramtest-100` seals the one package into
`build/fes-ramtest-100/` with the
`cores/fes-ramtest/toolchain.lock` HIP compiler slot, whose Yosys declares every fpga2sdram port. Its
timing gate covers the memory, capture and video domains, and the recipe checks
the synthesized fpga2sdram layout constants. Before sealing, it also requires
each of the 22 routed SDRAM address, bank, command and mask outputs to have one
direct `MISTRAL_SDROUT` pad driver, and each of the 16 DQ pins to be one
`MISTRAL_SDRIO` with its input, output and output-enable registers packed. This
checks register packing; it does not replace routed timing or board validation. `make build-fes-ramtest-quartus`
compiles the same RTL with Quartus 17.0.2 at 100 MHz; `RAMTEST_MHZ` selects one
of the other sweep rates (50, 120, 133, 143, 167). The SDRAM goes through the
shared `fes_sdram` controller and its DE10 PHY. A gamepad button, or a keyboard key the host
maps to one, stops the scans. The ABI has no memory opcode. Hardware results
are recorded in the [core README](../../cores/fes-ramtest/README.md).

### SDRAM external timing model

RAM Tester's external timing work lives in the nextpnr fork and is reusable
by other FES cores. Start with the
[IO-delay model and supported boundaries](https://github.com/DeanoC/nextpnr/blob/main/docs/mistral-io-delay.md),
[GPIO characterization](https://github.com/DeanoC/nextpnr/blob/main/mistral/tests/gpio-timing/README.md)
and [SDRAM board-budget fixture](https://github.com/DeanoC/nextpnr/blob/main/mistral/tests/ramtest-io/README.md).
[nextpnr #153](https://github.com/DeanoC/nextpnr/pull/153) merged the compiler
support and controlled hardware investigation;
[#155](https://github.com/DeanoC/nextpnr/pull/155) records the subsequent
placement study and incomplete external constraint coverage.

The model has distinct boundaries. `set_input_delay` and `set_output_delay`
provide external min/max requirements, reference edges and related-clock
phases. The opt-in `QUARTUS_17_0_2_RAMTEST` profile supplies fitted pad
envelopes for its documented device, pins, electrical settings and registered
IO configurations. Unregistered fabric IO uses a routing-ingress/egress
boundary and does not inherit that complete pad model or a characterized
fast-corner hold bound.

The existing `mistral/tests/ramtest-io/budget.py` combines the actual routed
forwarded-clock arrival with Etron EM63B165 -6 timing and explicitly supplied
board flight intervals and margin. Its example flight intervals are
unmeasured assumptions. For the inverted SDRAM clock, the chip's rising edge
corresponds to the controller clock's falling edge; the capture PLL phase
must remain related. A changed clock route requires a fresh clock-arrival
budget. Chip clock pulse width, load, turnaround and board/PVT qualification
remain separate checks. Reuse this machinery with a core's actual primitive
configuration and evidenced board inputs; neither internal Fmax nor a
historical RAM Tester hardware pass supplies another core's external timing.

The PC/XT retained-route uncertainty screen is
`scripts/screen_fes_pcxt_uncertainty.py`. It reads explicit TimeQuest increments
for each clock edge pair at all four corners and subtracts their conservative
maxima from every paired native setup/hold row. Missing budgets and unpaired
rows remain explicit failures. The diagnostic binds the original producer RBF
and embedded report to the clock-branch reference; it neither changes the
compiler model nor supplies external board requirements or hardware acceptance.

### HPS DDR ports

`cores/fes-common/rtl/fes_hps_ddr.v` is the shared `fes.memory.hps-ddr` port
module: the fpga2sdram cell in the generated layout (a 128-bit port and two
64-bit Avalon-MM ports) with a registered guard per port
(`fes_hps_ddr_guard.v`). Its two command banks capture accepted payloads
independently of controller readiness. The controller advances a registered
head pointer instead of enabling the whole payload register bank; a full
queue applies backpressure until a command retires. The core's execution reset holds the ports; the guard
then finishes a write burst the core started, with byte enables cleared, and
hides read data issued before the hold, because the controller cannot recover
a burst stopped midway. The endpoint parameter `ENABLE_HPS_DDR` advertises
capability bit 8. The runtime releases the FPGA ports only after identity and
the SDR mirror registers prove the layout.

`make sim-fes-application` checks eight capability combinations, shared wire
fixtures, interleaved input/identity/HOLD during blob loading, invalid command
isolation, full 16 KiB transfer and short replacement. It also tests the shared
I2S serializer. These host simulations do not establish hardware timing.

### Board-firmware splash

`cores/fes-splash/` is the U-Boot / intended Stop-idle splash bitstream: a
FogCast/FES mark plus autonomous motion on HDMI. It is board firmware. It is
not rooms, not attract ABI, and not a format-2 play package. FES pins the
tracked `sealed/fes-splash.rbf` in `image/build/native-inputs.toml`. Work on
this recipe in FES `sources/misteross`; standalone `DeanoC/misteross` is
retired for day-to-day work.

Video is CTA-770.3 1280×720p60 at the checked 50→74.25 MHz fractional PLL,
full-frame (the play-shell 320×240 mapping is not used). Linux programs the
ADV7513 through the HPS I2C bridge at X52/Y60. The core has no HPS GP mailbox
and no MiSTer user-io: command `0x0014` Probe has no responder, and command
`0x002f` HPS framebuffer is absent. There is no observed core-ID string.
U-Boot does not Probe. FES IdleRecipe must omit Probe and HPS fb.

The splash also carries an idle fpga2sdram cell driving the
`fes.memory.hps-ddr` layout. U-Boot's `bridge enable` writes
`staticcfg.applycfg` with this bitstream loaded, and the SDR controller keeps
that layout until the next boot; no later core can change it from Linux. The
recipe rejects a netlist whose cell carries other `cfg_*` values or a driven
command input.

`make sim-fes-splash` checks three full 1650×750 frames, the mark, motion, and
the I2C low-or-release board path. It writes `build/sim/fes-splash-frames/`
for visual inspection. `make build-fes-splash` (`scripts/build_fes_splash.py`)
is the generic OSS Yosys/nextpnr-mistral lane (GPU-router OFF, default
router, no HIP). It reuses the Pong PLL wrapper and the shared 50 MHz SDC,
keeps splash-owned HDMI/I2C QSF, and writes:

```text
build/fes-splash/core.rbf
build/fes-splash/build-inputs.json
build/fes-splash/build-summary.json
build/fes-splash/native-inputs-snippet.toml
sealed/fes-splash.rbf
```

The tracked `sealed/` copy is the FES `[splash_rbf]` / `[idle_rbf]` pin.
The same bytes are the boot core, FAT `/idle.rbf` loaded by the FES U-Boot
(`core=idle.rbf`), and the Stop idle core. A sealed RBF requires a clean committed
tree and `make toolchain`. `--synth-only` is a dirty-tree Yosys probe.
Quartus is not part of this recipe. No build command programs hardware.

To author another application, reuse the endpoint and fixed-video shell,
implement its image/asset consumer, declare only implemented interfaces, and
add a producer with tracked source closure and an exact manifest. Keep board
control in the runtime, package schemas in mister-packages, and library/session
context in FogCast. Shared RTL retains GPL-2.0-or-later notices from its source.
Multiple controllers, alternative timings and durable data are future contract
work. The autonomous and palette variants remain silent and keep their existing
single-PLL configuration and board ports.

### Shared application audio

Coleco also declares `fes.audio.pcm-s16-stereo-48k` and capability bit 4.
Its shared `fes_sn76489.sv` consumes a one-cycle write strobe, chip-clock enable
and data byte; console address decoding stays in `coleco_machine.sv`. Three
10-bit tone dividers and a TI 15-bit noise register feed a signed 16-bit mono
mix with 2 dB attenuation steps, duplicated into stereo. The programmable
interface follows the [TI SN76489AN data sheet](https://map.grauw.nl/resources/sound/texas_instruments_sn76489an.pdf).
The level table and latch/data approach reuse the earlier SMS implementation
from misteross commit `6f56a8f`; Coleco uses TI SN76489A noise feedback/output
delay and a period-zero reload of 1024, following the hardware-verified
[MAME chip implementation](https://github.com/mamedev/mame/blob/master/src/devices/sound/sn76496.cpp).
A fractional enable produces an
average 3,579,545 Hz chip clock from the 52.224 MHz system clock. This preserves
audio pitch independently of the reduced machine's CPU/video cadence.

`fes_audio_output.v` connects system-domain signed stereo samples to the
existing audio-domain serializer. A request/acknowledge handshake captures and
holds both words together; only handshake bits pass through synchronizers.
The source clock must continue running. One transfer is requested per stereo
frame; the completed snapshot becomes a later output frame (bounded latency,
not an audio FIFO). HOLD synchronizes into the audio domain and substitutes
zero, while PLL unlock gates data immediately and resets framing. Transfer
state survives lock loss to avoid interpreting a stale acknowledgement as a
new sample. V11 reaches two qualified PLL sites, so Coleco uses a shared fractional
417.792 MHz VCO for system 52.224 MHz (C8) and audio 12.288 MHz (C34), plus
the separate video PLL. The shared `fes_z80_ce.sv` supplies Coleco, SG-1000
and SMS with alternating CPU half-cycle enables at an exact average
3,579,545 Hz, independently of the 52.224 MHz transport and reset. Its phase
error stays below one system clock.
The TMS9918 logical raster now uses its independent fractional 60 Hz enable.
HDMI video timing stays 74.25 MHz and audio stays 48 kHz.
The producer checks all three timing domains and each audio output pad before
packaging. SG-1000 and SMS use the same shared 52.224/12.288 MHz
system/audio PLL and coherent PCM-to-I2S crossing.

`make sim-fes-coleco-audio` checks tone periods, attenuation, noise, coherent
asynchronous stereo transfer, serial padding, hold and lock loss. The existing
machine tests execute Z80 PSG OUT instructions in both memory timing models.
These are host simulations, not proof of audible HDMI output on a receiver.

`cores/fes-common/rtl/fes_audio_i2s.v` consumes signed 16-bit stereo PCM in its
12.288 MHz audio domain. It emits 3.072 MHz BCLK, 48 kHz LRCLK, 32-bit slots,
MSB-first data one BCLK after each LRCLK transition, and zero padding. LRCLK
low denotes left. `sample_tick` is high in the final MCLK cycle of a stereo
frame; at the next rising MCLK edge both input samples are captured together
for the next frame. A consumer advances its samples on that edge for the
following tick. Inputs from other domains need their own coherent CDC.

### Experiment lanes

```text
experiment RTL + constraints
  |-- sim ----> Verilator result
  `-- oss ----> Yosys -> nextpnr-mistral/Mistral -> top.rbf
```

`sim` checks the experiment's logical behavior with Verilator. Simulation jobs,
production source lists, and OSS synthesis flags come from the closed experiment
policy. Simulation-only models never enter synthesis.

`oss` uses only the pinned repository-local tools described by
`toolchain.lock`; registered core recipes select their corresponding
`cores/fes-<core>/toolchain.lock`. nextpnr writes a compressed Cyclone V RBF
(`--compress-rbf`) so the FPGA manager can reach CONF_DONE. Generated
sources and tools live under `build/toolchain/`. Build output lives under
`build/oss/<experiment>/`.

Primitive experiments have no Quartus project. A described core may still
offer `make build-fes-*-quartus` as a manual development check. That recipe
is not the product bitstream and is not a fallback when the HIP seal fails.

## Shared compiler installation

The PC/XT Quartus sealer selects Yosys by the exact binary SHA256 in its
Quartus lock. Shared-cache selection verifies the published install's source
pin, original build key, host architecture and complete read-only closure,
then holds its prune lock for the build. A newer provisioning recipe may
create a different install of the same source commit; it does not replace
the explicitly pinned binary. Missing or corrupt pinned installs fail closed.
Pruning reads binary pins from the selected Git ref's Quartus locks and keeps
matching source/binary installs even when their bootstrap recipe or compiler
differs from today's provisioning identity. Uncommitted lock edits do not
change retention; aged installs become collectible when their committed pin
is removed or moved.

Registered FES producers select compiler pins from their corresponding
`cores/fes-<core>/toolchain.lock`. The shared cache holds one install per tool,
commit and build configuration, not one per lock, so locks that pin the same
Yosys or Verilator share it: Menu and ZX81 (nextpnr `1eecf877`), Pong
(`552ba246`), RISC-V (`8f453ebc`), Apple II, C64 and Atari ST (`5fe55f3d`),
Spectrum (nextpnr main `bd7a1c0d`) and Coleco (Yosys `a4f4f071` with nextpnr
`bec82e36`) differ only in the installs those pins name.
Producers select that cache only through an explicit `--cache-root` argument or the Make
`CACHE_ROOT=` variable. Ambient `FES_TOOLCHAIN_CACHE_ROOT` is not a policy
selector for registered producers. HIP (`gpu-router=HIP`,
`hip-architectures=gfx1100;gfx1201`) is the standard FES nextpnr lane:
nextpnr commands include `--router gpu`, build records store that HIP
configuration, and route evidence must name a live HIP backend rather than a
CPU-reference fallback. Each `make toolchain-fes-<core>` target provisions
the matching core lock. `make toolchain-fes` provisions the repository-level
lock for consumers that still select it, and `make toolchain` remains
GPU-router OFF for generic OSS experiments. `make toolchain` and
`make toolchain-fes` share `build/toolchain`; the last one run wins.
`CACHE_ROOT=… make …` and `make … CACHE_ROOT=…` are both valid shared-cache
forms; Make clears `MAKEFLAGS`/`MFLAGS` for those producer recipes. Omitting
`--cache-root` / `CACHE_ROOT` selects the local HIP install that the
producer's own `make toolchain-fes-<core>` target writes without a cache
(`build/toolchain/fes-<core>`, or `build/toolchain/zx81-expansion` and
`build/toolchain/fes-coleco-socket-v2`), so a core whose lock moves never reads
another lock's tools. Quartus
Coleco/SG-1000/SMS recipes are oracle-only. The ZX81 family's Quartus Lite
recipe is its registered producer, and its nextpnr build is advisory. No
Quartus recipe is a nextpnr fallback.
For a shared cache, the same `CACHE_ROOT=/absolute/cache` spelling selects
the FES HIP toolchain for every registered `toolchain-fes-<core>` target;
doctor and doctor-strict use that same selection. An explicit
`FES_TOOLCHAIN_CACHE_ROOT` remains accepted and wins when it agrees with
`CACHE_ROOT`.

The cache supports one user on one Linux x86-64 glibc host. Each tool's
install lives at `<cache>/tools/<tool>/<key>`. Its key reads:

- the tool's pin (repo and commit only, through `scripts/lockfile.py`; the
  lock's rationale text and its bytes are not part of it);
- the complete isolated build driver (`scripts/bootstrap-build.sh`), its
  launcher and the lockfile reader. Shared checkout, environment preparation,
  tool recipes and the helper that reads selected commits all remain in the
  key. The cache coordinator (`scripts/bootstrap.sh`) no longer enters it;
- the normalized host and compiler probes, including the resolved build
  utilities, without the kernel release or the accelerator compiler.

The coordinator may change cache bookkeeping without rebuilding compilers. It
holds the per-install lock, but the isolated driver independently rechecks its
planned key, lock and empty build roots, scrubs its build environment, builds,
stages evidence and publishes before the coordinator resumes. Consumers verify
the published closure again. A change of build driver or lockfile reader moves
the key; a coordinator-only change does not. The first use of this split makes
new keys. Historic committed refs still keep their old bootstrap digest for
pruning, and exact binary-pinned Yosys selection continues to verify the full
old install rather than silently selecting a replacement. Audited producer
closures omit the coordinator; broad fallback closures still include it under the
frozen identity policies, so those producer toolchain identities still change
when it changes. The authenticated cache helper remains a producer toolchain
input. Cache maintenance is a separate executable: it imports the verifier but
producers do
not import maintenance, so an eviction-only edit does not change their audited
source identities. Broad fallback closures still include both files.

Only nextpnr adds the OFF/HIP/CUDA configuration, the accelerator compiler
and backend environment, and the Mistral pin it compiles against. The HIP,
OFF and CUDA lanes of a lock therefore share Yosys, Mistral, Verilator and
openFPGALoader. Each install's own lock covers its private source/build
directories and publication; after a verified publication bootstrap deletes
`src/` and `build/`, keeping `install/`, the small `evidence/` records and
`ready.json`. The Mistral install also carries the database sources producers
pin (`share/mistral/source`, `scripts/rom_map.py`). An install keeps the
compiled-in absolute prefix and is consumed in place; its ready manifest
authenticates the complete install/support-file closure, internal links, and
evidence before any tool path is used.

The registered DE25 pc386 Quartus producer uses the pc386 lock's GPU-off
(`OFF`) slot because it runs only locked Yosys before Quartus place and route.
HIP and CUDA remain explicit slot choices for pc386 netlist and nextpnr users;
the DE25 seal wrapper does not infer a GPU backend from the host.

For a direct `toolchain_cache.request_from_environment` request, the GPU
router is chosen from the explicit `gpu_router` argument, then
`FES_TOOLCHAIN_GPU_ROUTER`, then `OFF`. Core producers can pass their chosen
lane explicitly, so their default need not be the direct request's default.
An omitted selector does not discover the host's GPU or search another lane.
Nextpnr lookup and verification errors include the requested `gpu-router`
alongside the underlying error. Check that lane against the producer's choice
before interpreting a missing install as cache damage; explicitly request the
intended lane rather than changing cache contents or accepting another key.

A consumer that resolves an install holds a shared lock on it until the
process exits and stamps the lock file's mtime as its last use; publishing a
new install also stamps its lock file's mtime.
`make toolchain-prune CACHE_ROOT=…` (`scripts/toolchain_cache_maintenance.py prune`) reports
the installs that no `toolchain.lock` on `origin/main` pins for this host and
nobody used in `KEEP_DAYS` (default 14), and removes them with `APPLY=1`.
Passing `MAX_GB=…` (`--max-gb`) or setting `FES_TOOLCHAIN_CACHE_MAX_GB` adds a
size cap in GiB: after age-based pruning, any remaining unpinned installs are
evicted least-recently-used first until the retained cache is within the cap,
and when `FES_TOOLCHAIN_CACHE_MAX_GB` is set during a build, `publish_install()`
starts the maintenance executable after publication (logging evictions
to stderr). The cap is validated before publication; the maintenance request
carries the publisher’s selected keys and host/compiler identities. Failure to
start or run maintenance warns without invalidating an already published install.
Bootstrap scrubs the variable from its build environment and
forwards it to the publish helper alone (`publish --max-gb`). Bootstrap
releases each install's lock as soon as that tool is published or hit, so that
eviction also keeps the installs pinned at `HEAD` and every install the lock
being built selects.
For GPU tools (`nextpnr`), pinned retention also requires matching
a kept GPU lane's configuration, accelerator compiler, and backend environment
(repeatable `--gpu-router` or `GPU_ROUTERS`/`GPU_ROUTER`, defaulting to every
lane this host can build, with `--hip-architectures` / `--cuda-architectures`),
so obsolete lane or accelerator-toolchain variants age out via `KEEP_DAYS` or
`MAX_GB`. It never removes an install whose lock a build or consumer holds,
removes failed builds, and considers the per-lock `slots/` of the old layout
only with `LEGACY_SLOTS=1`, judging their last use by their binaries' access
times.

`FES_TOOLCHAIN_GPU_ROUTER` (default `OFF`) selects the lane.
`FES_TOOLCHAIN_HIP_ARCHITECTURES` (default `gfx1100;gfx1201`) and
`FES_TOOLCHAIN_CUDA_ARCHITECTURES` (default `86`) select the device targets;
`scripts/bootstrap.sh` passes them to nextpnr as `CMAKE_HIP_ARCHITECTURES` or
`CMAKE_CUDA_ARCHITECTURES` and to `scripts/toolchain_cache.py` as
`--hip-architectures` / `--cuda-architectures`. A CUDA nextpnr install records
`gpu-router=CUDA; hip-architectures=unused; cuda-architectures=86`, and its
key covers the architecture list. HIP and OFF configurations carry no CUDA
field, so their keys do not depend on it. The default builds native sm_86 code
(RTX 3070/3090), so routing never JIT-compiles PTX; that JIT fails with "the
provided PTX was compiled with an unsupported toolchain" when the NVIDIA
driver is older than the CUDA toolkit. The list takes explicit CMake entries
such as `86`, `75;86` or `86-real`; `native` and `all` are rejected because
they do not name a reproducible identity. The shared lane rejects the CMake
environment selectors `CUDAARCHS` and `HIPARCHS` unless the router matches and
the value equals the selected list, because CMake would otherwise build a
different binary under the same key. CUDA producers (`gpu_choice("CUDA")`)
authenticate the nextpnr install named by `FES_TOOLCHAIN_CUDA_ARCHITECTURES` (default
`86`). That configuration is the nextpnr tool identity, so the package build
id records the selection.

A failed or interrupted build leaves a partial install and no ready manifest.
Consumers refuse it; the next bootstrap, holding that install's exclusive
lock, removes it and builds again. The legacy sourced `scripts/env.sh`, `scripts/run_sim.sh`,
Make simulation goals, `scripts/program.py`, and generic `make oss` paths
reject a set `FES_TOOLCHAIN_CACHE_ROOT` rather than selecting a local or
ambient tool; only the FES Python recipes consume the shared installs. FPGA output schemas and the `BUILD_ID` algorithm are unchanged,
although tool hashes and resulting artifacts may differ when a shared compiler
is used.

## Experiments

The closed record of what each `experiments/NNN_*` design proved is the
[OSS experiment catalog](../oss-experiments.md). How to run or extend that lane
is [OSS place-and-route testing](../oss-pnr.md). Those notes are not core recipes
and do not accept a later package that reuses the same primitive. Unknown
experiment names are rejected by `scripts/experiment_policy.py`.

## Freeze-scaffold cartridges

The DE10-Nano has no partial reconfiguration. A composed cartridge is one
full-chip RBF. Pass-1 place-and-route writes an empty 901 socket. Pass-2
merges cart JSON into that routed shell:

```
nextpnr-mistral --json routed.json --fes-scaffold --fes-cart cart.json \
  --no-pack --router gpu
```

nextpnr stitches `plug_addr` from primitive FF Q ports (Yosys aliases
`plug_addr[5:0]` onto `gp_in[15:10]`), unbinds `plug_rdata` without a logic
BUF, and forces cart M10K `CLK1` onto the shell clock. `scripts/link_static_rbf.py overlay`
then copies CRAM for tile columns 21–33
(`experiments/901_plugged_base/link.toml`, `overlay_mode = "cram_rect"`,
`require_slot_only`) onto the pass-1 shell and refuses bits outside that
rectangle. Classify ignores sx120f ECC/CRC columns 41, 42, 45 and 49.
A taller 904 occupancy also flips companion strips 43, 46, 47 and 50.
`overlay_mode = "m10k_ram"` remains INIT-only for the 890/891/892 isolation
trio. `overlay_m10k_init_bt` is the byte-file form of that same RAM-mux
replacement for a 1024×10 lane: payload bits `[7:0]`, padding bits
`[9:8]` clear, four lanes per 40-bit word. The stored mux is that chunk
after nextpnr's `permute_init` permutation and inversion. The ZX81 machine reads BASIC
through `zx81_dpram` (`ADDRWIDTH` 14, address `{1'b0, rom_a[12], rom_a[11:0]}`)
from the user-supplied 8 KiB BASIC image (`FIRMWARE_INIT`). The OSS package
uses `zx81_rom_link` instead and leaves those lanes empty.
`FES_ZX81_ROM=<edition 3 ROM> make sim-fes-zx81-rom` checks the simulation
port.
`link_static_rbf.py init` applies one such lane to a placed RBF and reads
the RAM muxes back from the recomposed bitstream. `init --basic` writes all
eight lanes onto the column-26 proof sites. `init --machine` writes them
onto column 5, rows 73–80, and the receipt carries the 8 KiB image digest.
`890_slot_m10k` is the BEL-locked block at `MISTRAL_M10K.26.1.0`.
`893_zx81_basic8` places the eight legal column-26 M10Ks
(`26.1`, `26.2`, `26.5`, `26.6`, `26.9`, `26.10`, `26.13`, `26.14`).
The OSS `fes.zx81` recipe instantiates `zx81_rom_link` under
`FES_ZX81_ROM_LINK`, so no ROM is a package input. Simulation keeps the
`zx81_dpram` hex path. The sealed package stays the empty socket; launch
splices BASIC into the programmed bitstream.


The single-socket `expansion` Go path admits the versioned ZX81 full-height socket or
the Coleco CPU-bus rectangle `(1769, 32, 2806, 1034)`, selected by the exact
slot/map pair. A Coleco manifest may also declare
`fes.coleco.response-boundary/4`: exactly two fixed shell-response CRAM
coordinates and each cart bit's resulting value. The linker requires both
bits to change as declared, applies them with the socket overlay and rejects
every other outside change. This patch does not enlarge the socket rectangle.
Changed Coleco frames regenerate their checksums; the existing ZX81 `Link`
behavior and output remain unchanged.

The Commodore 64 cartridge bus `fes.expansion.c64-bus` 1.0 uses
`fes.c64-bus.sockets/1`: socket 1 is the ROM window and socket 2 is the I/O
window, reusing the Apple II slot 2 and slot 4 placement rows and CRAM
rectangles `(1769,32,2806,1722)` and `(1769,1722,2806,3442)`. The runtime
admits only those two sockets.

The Apple II slot bus `fes.expansion.apple2-bus` 1.0 uses the multi-socket
layout `fes.apple2-bus.slots/1`: physical sockets for slots 2, 4, 5 and 7,
stacked in placement columns 24–28 at rows 1–18, 21–38, 41–58 and 61–78, with
disjoint half-open CRAM rectangles `(1769,32,2806,1722)`,
`(1769,1722,2806,3442)`, `(1769,3442,2806,5162)` and `(1769,5162,2806,6882)`.
Each card manifest carries `slot_index` (sorted between `slot` and
`slot_major`); single-socket manifests must omit it. `ComposeSlotsContext`
links any combination of cards, comparing every card with the original
shell and admitting its changes only inside its own rectangle, and
`ComposeSlotsROM` adds the format-3 ROM link, rejecting ROM destinations in
any socket. The v2 composition ID is SHA256 of `fes-composition-v2`, NUL,
package ID, NUL, `slot:expansion-id` NUL per card in ascending slot order,
then the linked-payload SHA256. The single-socket `Compose` path rejects
multi-socket cards.

### Video parts

The native-pixel prototype is a separate internal fabric,
`fes.fabric.video.native-pixels` 1.0. `coleco_native_video.v` emits one
indexed4 active pixel after the registered VDP reads settle; it owns no frame
RAM or HDMI timing. `fes_native_cdc.v` transfers a held token from the 52.224
MHz machine clock to the 74.25 MHz output clock. It reports an overrun as an
invalid token and retains the latest undelivered HOLD control. The generic
`fes_native_video.v` owns packed double-buffer capture, complete-frame
publication at output frame boundaries, centered 2x scaling, and optional
scanlines. Its packed RAM read address is combinational; scanout registers the
returned pixel and matching raster metadata. The separate PC/XT adapter uses
three banks and registers both the packed address and each bank's local RAM
read before bank/palette selection, with matching metadata latency.
Source pauses repeat the last complete frame. HOLD keeps HDMI
timing running, mutes RGB and aborts incoming/pending frames.

`make sim-fes-native-video` exercises the consumer and clock crossing;
`make sim-fes-coleco-native` exercises the actual registered Coleco VDP source.
`make synth-fes-native-video CACHE_ROOT=/absolute/cache` runs authenticated
locked diagnostic synthesis of both effects, verifies 48 M10Ks and one RAM
clock, and records source hashes/tool identity beneath
`build/synth/fes-native-video/`. This accepts working-tree sources; it supplies
no placement, timing, sealed-package or hardware evidence.
The optional `FES_COLECO_NATIVE_VIDEO_DEV` top-level branch instantiates the
native consumer inline, with `FES_NATIVE_SCANLINES` selecting its effect.
The inline path remains a host simulation prototype. The separate native
producer and admission path use the wider closed layout below;
FES factory package selection uses that native layout. Native physical
linking requires fresh exact-shell placement, containment and timing evidence;
the raster reservation has only 16 M10Ks and cannot hold native frame capture. The
[native contract](../../../mister-packages/docs/video-parts.md#native-active-pixels)
defines token validation and the initial geometry/encoding. Future RGB, SMS,
CRT and DDR profiles require separate implementation and evidence.

The first video-parts layout is `fes.coleco-video.parts/1`. It reserves a
Coleco bus 2.0 socket at placement columns 24–28, rows 1–19, and a video
socket at columns 24–28, rows 23–38. Their half-open CRAM rectangles are
`(1769,32,2806,1800)` and `(1769,1800,2806,3442)`. The video-socket
shell declares optional `fes.fabric.video.raster-rgb888` 1.0; it retains the
fixed-720p60 external interface and the base package's GP capabilities and
BUILD_ID during composition. Select `video_socket=True` or `--video-socket`
for this raster lane. The standalone producer default remains the CPU-only socket.

The native layout is `fes.coleco-native-video.parts/1`, selected by
the optional `fes.fabric.video.native-pixels` 1.0 package marker. Its video map
is `fes.coleco-native-video.socket/1`, at placement columns 5–38, rows 23–38,
with the wider half-open CRAM fence `(124,1800,3906,3442)`. The CPU bus 2.0
socket retains `(1769,32,2806,1800)`. The sealed native producer is selected by
`native_video=True` or `--native-video-socket`; it cannot also select the raster
socket. The native marker version fixes 256×192 TMS9918 Index4 source pixels.
The shell owns the source adapter, clock crossing, clocks and HDMI/audio
delivery; a required direct or scanline video part owns frame capture and
720p timing/output. A vacant native socket has no built-in output. The sealed
native shell places `fes_display_plane` on the part response before the HDMI
pins, reports a 512×384 picture at (384, 168), and declares required
`fes.memory.hps-ddr`, `fes.video.session-display` and
`fes.fabric.video.display-plane` 1.0. Direct and Scanlines stay inside the
fence and do not see launcher pixels. These
assets use the existing archive grammar and exact-shell bindings. FES selects
this producer for factory publication; FogCast resolves the household preference
against matching installed parts. A missing selected part cannot fall back to
the vacant native shell. Older raster packages retain their existing behavior.

The native shell tries the ten seeds `3,4,5,1,2,6,7,8,9,10` at HeAP timing
weight 2000, then the same seeds at weight 1000 if needed. The bounded search
stops at the first complete route meeting all three clock requirements, with a
600-second limit per attempt. The CPU-only and raster variants retain their
ten-seed, weight-2000 search. The ordered weights, mode, attempt budget and
timeout enter the build identity; route evidence records the selected seed
and weight. This fallback does not establish timing margin for a later build.

The native producer proves every FF/RAM clock traces through only transparent
buffers to the declared input buffer, then normalizes all clock pins to that
boundary before frozen import. The locked importer reconnects every traced
clock alias, including both ports of an SDP M10K.
RAM modes, write enables and data paths remain identical. `cart-synth.json`
retains the original synthesis output; the build summary binds both netlist
hashes and clock-pin counts. Routed validation still requires every active
part clock pin to use `pixel_clk` before a part can be published.
Native composition checks every decoded CRAM bit against its exact rectangle
and copies every in-fence change. It uses no legacy whole-column exclusions:
those columns also contain real routing bits used by the wider native part.
The producer independently requires its preview to match the entire routed
CRAM, and the target Go linker applies the same strict rectangle. Frame CRCs
are regenerated by the codecs. Existing raster/CPU composition policy remains
unchanged.

The [shared fabric contract](../../../mister-packages/docs/video-parts.md)
defines RGB888, DE/HS/VS, pixel enable, start-of-frame, end-of-line, HOLD
and a required-zero reserved bit. In the raster layout all video logic uses
`pixel_clk` at 74.25 MHz. The shell owns clocks, HDMI, HPS and I2S.
Request and response registers add two pixel clocks of latency to the
entire raster word. A vacant socket selects the equally delayed machine
raster; a linked direct or scanline part asserts response CE to select its
output. Audio follows the existing machine path.

`build_video_part.py` builds each part against the exact sealed shell,
adapting its public RTL interface to the compiler's packed cartridge ports.
It checks timing, clock ownership, the original configuration header and
every changed CRAM bit before publishing an archive. Pixel clock coverage
anchors lie inside the video fence; CPU anchors remain frozen. Part outputs
retain logic drivers through separate synthesis, avoiding input/output alias
collapse during packed-port merge. This uses the locked Coleco compiler
without a new compiler ABI.

`ComposePartsContext` requires one video part and permits one Coleco bus 2.0
expansion. It validates both against the original shell, rejects duplicate
roles, mismatched layouts and outside-region writes, then composes disjoint
regions in canonical role order. Its identity binds the base package ID,
layout, selected part IDs and resulting payload digest. Legacy single-socket
composition rejects video parts. The target independently recomposes the
developer transfer and retains separate part status alongside base identity.
Native and raster slot/map pairs are admitted only in their matching closed
layout; mixing them cannot relabel a shell or enlarge the old raster fence.
The host-only raw `fes-parts-link` diagnostic defaults to the raster layout;
native inputs require `-layout fes.coleco-native-video.parts/1`. The sealed
FogCast `fes-parts` command selects the layout from the exact package marker.
This is full-chip download-time composition; changing a selection requires
another load. FogCast owns library/profile selection and its installed part
inventory. FES builds the direct and scanline profiles against the selected
package and publishes a separate sealed `core-video-parts` tree. Its canonical
index binds the exact shell package, profile, part identity and archive
digest/size. Compiler evidence and the frozen routed netlist remain in host
caches; they are not installed on the target. Reuse validates the current
functional inputs and original provenance, then independently checks the
configuration header, actual CRAM fence, timing and clock/resource ownership.
Other native geometries, DDR scanout, variable modes and audio parts remain
subsequent work. Launcher overlays and surrounds belong to the shell's
[display plane](#display-plane), after the part.

### Display plane

`cores/fes-common/rtl/fes_display_plane.v` implements the
`fes.video.session-display` plane and `fes.fabric.video.display-plane` 1.0
([contract](../../../mister-packages/docs/session-display.md)). A shell feeds it
the finished 720p word in the video-part response layout (RGB888, DE, HS, VS,
CE) after any part, and drives the HDMI pins from its output. The plane:

- crosses GP opcodes 18–21 from the system clock in `fes_display_cdc`;
- derives raster coordinates from the word's DE and VS edges and locks after a
  whole frame matches the fixed 1650×750 timing with CE set;
- reads premultiplied RGBA from the HPS DDR window through `fes_menu_video`;
- blends `P + M × (256 − a − (a >> 7)) / 256` per channel with three unsigned
  9×9 DSP products and saturation;
- delays the whole word by three pixel clocks, so RGB and sync stay aligned;
- reports the shell's machine picture rectangle through MENU_INFO 14–17.

A closed, faulted, unlocked or reset-held plane returns the machine word
unchanged. Losing lock or missing a pixel while visible is a scanout fault.
`make sim-fes-display-plane` checks exact passthrough, the blend at alpha 255,
128, 64 and 0 (saturating), the fixed latency, lock/relock and fault return.
The ZX81, Spectrum models and native Coleco shells currently use the plane;
[the display pipeline](../../../../docs/display-pipeline.md) lists the other
current and planned core paths.

The `expansion` Go module also provides `LinkROM` and the standalone
`fes-rom-link` diagnostic. They patch mapped M10K INIT bits directly in decoded
frames and regenerate the affected EDCRC/CRC16 checksums, preserving other CRAM
bits, the ORAM/PRAM header and compressed/uncompressed representation. No Python,
Mistral executable or device database is needed by that linker. Context
cancellation is checked during decoding, validation, patching and compression.
The current encoding is 1024x10, with two zero padding bits per input byte;
ROM input must have the exact declared binary size. All-zero ROMs are valid.

`scripts/rom_map.py` extracts the eight ZX81 machine sites. The production
`build_fes_zx81_oss.py` recipe authenticates the three Mistral database files
against SHA256 pins taken from the selected compiler commit. The database
snapshot is checked before compilation and again before export; mutable compiler
source directories are not assumed to be covered by `FunctionalInvocation`'s
installed support inventory. The pins, ROM encoding and package format enter
functional build identity alongside the extractor and codec source closure.

Map export requires all eight routed `machine.rom.lane0` through `lane7` cells
at their fixed column-5, row-73–80 `NEXTPNR_BEL` placements, with 1024x10
asynchronous read parameters and empty INIT. It also decodes the actual base RBF
and checks every mapped INIT bit is blank. Explicit destinations are Mistral
linear CRAM addresses in stored-bit order, bound to the base RBF SHA256.

The producer writes a format-3 `manifest.toml`, `core.rbf`, and `rom-map.json`;
its sealed ROM is `machine-rom`, role `firmware`, source size 8192. The same exact
manifest and map bytes enter the immutable package and archive. Database hashes
are retained in the build summary. Failed validation removes the new map,
manifest and RBF. ROM uploads supply bytes only and cannot select destinations.
The standalone extractor remains a diagnostic tool; its unsealed output does
not constitute a production package.

Host diagnostic (use a blank ZX81 OSS RBF and its selected Mistral sources):

```sh
python3 scripts/rom_map.py --mistral-source /path/to/selected/mistral \
  --base /path/to/blank.rbf --output /tmp/rom-map.json
cd expansion
go run ./cmd/fes-rom-link -base /path/to/blank.rbf -map /tmp/rom-map.json \
  -rom /path/to/8192-byte-rom.bin -output /tmp/initialized.rbf
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build \
  -o /tmp/fes-rom-link-arm ./cmd/fes-rom-link
```

The diagnostic publishes its output only after a successful link; it does not
program hardware. Synthetic Mistral fixtures exercise bit ordering, frame
checksums and preservation outside INIT. They are not routed-core or physical
acceptance. The first ARMv7 exact-kit diagnostic linked a production ZX81 ROM in
3.20–3.26 seconds; that result does not establish image acceptance. A five-iteration host benchmark on an Intel Core Ultra 7
270K Plus measured 99.6 ms/link and 18.0 MB allocated/link for the eight-block
random-ROM fixture (Go 1.26.5, linux/amd64). Allocated bytes are not peak RSS;
this is not an ARM performance claim. Reproduce with `go test ./... -run '^$'
-bench BenchmarkLinkROM -benchtime=5x -benchmem` from `expansion/`.

Commands, cart-authoring rules and kit probes live in
[OSS place-and-route testing](../oss-pnr.md#freeze-scaffold-cartridges).
`scripts/build_fes_slot.py` is the compose entry point; it fails
closed unless `nextpnr --help` advertises `--fes-scaffold` and `--fes-cart`.
The locked nextpnr `9128800f` provides those flags after `make toolchain-fes`.
It also corrects pass-through LUT masks for `MISTRAL_BUF` routing cells:
the earlier `d672fade` emitter could write all-ones masks despite successful
simulation and timing. The selected PR #73 revision has an emitted-bitstream
regression covering buffers, inversions, ordinary LUTs and initialized MLABs.
That compiler regression does not replace hardware acceptance of rebuilt cores.
`NEXTPNR_MISTRAL` overrides the binary. ZX81 carts compose onto
`904_zx81_socket` with the same linker. This path does not seal `fes.zx81`
and is not FogCast format-3.
