# Project map

FES means FPGA Emulation System. It is the parent integration repository:
its first-party modules share one Git repository, with common build and
validation commands. Source paths remain under `sources/` while module
ownership stays explicit.

The live tree is [fes-system/fes](https://github.com/fes-system/fes).
**DE25-Nano** is the primary board; bare-metal FesOS and DE25 Linux are
co-equal first-class DE25 OSes
([ADR 0018](adr/0018-de25-dual-os-parity.md), superseding
[ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)). **DE10-Nano**
is the lite option and stays supported. [What FES is today](what-fes-is-today.md)
lists every core and port and their state.

## What each part does

| Module | Runs where? | Owns | Start reading |
| --- | --- | --- | --- |
| FES | Development/build machine | Component selection, compatibility checks, build orchestration and integration evidence | [README](../README.md), [core status](core-status.md), [build entrypoint](../scripts/build.py) |
| FogCast | Host machine and target | UI, library, host APIs, transfers and the network-facing target agent | [README](../sources/FogCast/README.md), [architecture](../sources/FogCast/docs/ARCHITECTURE.md) |
| libmister-runtime | Kit ARM CPU | Local hardware lifecycle, FPGA programming, media/input delivery and return to idle | [README](../sources/libmister-runtime/README.md), [architecture](../sources/libmister-runtime/ARCHITECTURE.md) |
| misteross | Development/build machine | FPGA sources, simulation, compilation and RBF bundle export. OSS place-and-route experiments and described cores are different jobs | [README](../sources/misteross/README.md), [OSS experiments](../sources/misteross/docs/oss-pnr.md), [cores](../sources/misteross/docs/cores.md) |
| mister-packages | Development/build machine | Shared board/register/system definitions and C++/Go generation | [README](../sources/mister-packages/README.md), [definitions](../sources/mister-packages/packages) |
| FesOS / `platform/embedded/` | DE25-Nano | Co-equal DE25 OS alongside DE25 Linux ([ADR 0018](adr/0018-de25-dual-os-parity.md)): native-Go Tenfoot, injected services and DE25 drivers | [Embedded base](../platform/embedded/README.md), [architecture](../platform/embedded/ARCHITECTURE.md) |
| Native core families | Family repositories, assembled into misteross | One family's RTL, simulations, producers, locks and recipes | [Native core repositories](native-core-repos.md) |
| Distribution | [fes-distribution](https://github.com/fes-system/fes-distribution) | What ships: the fes pin, core pins, catalog spec and the nightly that takes over from this repository's | [Its README](https://github.com/fes-system/fes-distribution#readme), [ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md) |
| MiSTer ports | `fes-system/<Core>_MiSTer` forks | Port metadata, licence scan and Quartus Pro builds against the DE25 MiSTer shell | [MiSTer ports](mister-ports.md) |

FogCast contains several logical areas that agents can work on separately:

- Host API: `cmd/fogcast-api` and `internal/hostapi`.
- Library and application services: `catalog`, `fogcast` and related packages.
- Tenfoot client: `cmd/fogcast-tenfoot` and its component guide.
- Target agent: `cmd/mister-agent`, `internal/agent` and `internal/httpapi`.
- Native runtime adapter: `internal/misterruntime`.
- Appliance updates: `cmd/fes-update`, `internal/applianceupdate`, and the
  public `appliance` schema/store module consumed by FES boot and the target agent.
- Stable boot selection and watchdog: FES `platform/cmd/fes-boot`,
  `platform/internal/applianceboot`, and `platform/internal/bootlinux`.

These are routing starting points, not permission to change every directory in
an area. Trace the relevant call path and choose a bounded scope first.

## A native game launch

```mermaid
flowchart LR
  UI[Tenfoot UI] --> Host[FogCast host]
  Host -->|network requests and content| Agent[FogCast target agent]
  Agent -->|local socket| Runtime[mister-runtime]
  Runtime -->|program core and deliver media/input| FPGA[FPGA core]
```

The host chooses the game and its content. The target agent receives requests
and coordinates the session. The runtime performs the physical transitions.
The FPGA executes the loaded core. Quartus and misteross are build-time tools;
a game launch does not compile an FPGA design.

On DE25, the HDMI+PR shell keeps HDMI resident and hot-swaps core personas.
MiSTer ports run on the DE25 MiSTer shell. FPGA products run only as described
FES packages through local protocol 2. Explicit contained raw-RBF diagnostics
remain available for hardware bring-up. Main_MiSTer is a comparison reference,
not a supported launch backend.

## How a build fits together

Both Linux profiles bootstrap with board-specific MENU firmware. Playable cores
come through the catalog. The [support matrix](support-matrix.md) records
release scope, quality, freshness and check level. The [forward plan](plans/forward-plan.md#tiers)
assigns quality per machine and board. Use the [recipe registry](../config/core-recipes.toml)
and [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml) to establish which board variants
and pinned ports can actually be built.

The [image artifact workflow](image-artifacts.md) assembles Linux bootstrap
software and MENU from selected bytes for DE10 ARMv7 or DE25 AArch64. The
[kit software workflow](kit-software-releases.md) updates Linux target software,
including Tenfoot, independently of the base OS. The [DE25 FesOS base](../platform/embedded/README.md)
builds Tenfoot into the primary DE25 bare-metal application; DE25 Linux is
the backup path.

mister-packages definitions generate checked-in consumers used by the runtime
and FPGA source, and describe upstream core sources. FogCast consumes the
runtime-advertised ABI registry without a second static Go allowlist. misteross
produces the FES package set. FES snapshots committed module sources, checks that their
definitions and external-artifact policy agree, then invokes the FES `image/` recipe to assemble
the agent, runtime, libraries and ordered package set. FogCast remains an input
(agent, kit and extra-core selector) via `FOGCAST_DIR`.

The Spectrum, the Atari ST and the ZX81 live in their own family repositories,
[fes-spectrum](https://github.com/fes-system/fes-spectrum),
[fes-atari-st](https://github.com/fes-system/fes-atari-st) and
[fes-zx81](https://github.com/fes-system/fes-zx81), each with its recipes in
`fes/core.toml`. A family is in-tree or pinned, never both.

## Directory guide

| Path | Purpose | Edit it? |
| --- | --- | --- |
| `AGENTS.md`, `CLAUDE.md` | Common working instructions for every agent | For parent workflow changes |
| `Makefile` | User-facing parent commands | For parent command changes |
| `profiles/` | Active native integration build settings | Integrator-owned |
| `config/core-recipes.toml` | In-tree native package producers, plus the `families` list | With recipe or family-registry changes |
| `config/cores.toml` | Core pins, until fes-distribution's copy is the only one ([ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md)) | Reviewed pin PRs |
| `config/core-library.toml`, `config/catalog-v2/` | First-party library standing, and the catalog spec until fes-distribution's copy is the only one | With catalog changes |
| `config/core-ownership.toml` | Paths a core owns for rebuild and nightly rules | With ownership changes |
| `config/core-interfaces.toml` | Majors of core interfaces with no `mister-packages` contract | When a producer declares a new one |
| `scripts/inputs.py` | Committed module selection and generated runtime assembly inputs | Parent implementation |
| `scripts/consistency.py` | Generated consumer, fixture and external source-pin checks | Parent implementation |
| `scripts/cores.py`, `scripts/native_core.py` | Pin checks and native-family assembly | Parent implementation |
| `image/` | Native Buildroot, container and SD/rootfs assembly | Parent image recipe |
| `scripts/build.py`, `scripts/native_dev.py` | Clean and incremental orchestration | Parent implementation |
| `platform/` | FES-owned appliance boot selector (`fes-boot`) and Linux boot helpers | Parent boot source; built against the selected FogCast `appliance` module |
| `platform/embedded/` | Co-equal DE25 OS alongside DE25 Linux ([ADR 0018](adr/0018-de25-dual-os-parity.md)): native-Go Tenfoot, injected services and DE25 drivers | Co-equal DE25 OS path; both FesOS and Linux stay at parity |
| `scripts/appliance.py`, `scripts/appliance_media.py`, `scripts/platform.py` | Versioned releases, bootstrap and provisioned appliance card files | Parent assembly; see [the release guide](appliance-releases.md) |
| `scripts/bundle.py`, `scripts/environment.py` | Bundle validation and build environment | Parent implementation |
| `tests/` | Parent regression tests | With relevant parent behavior changes |
| `sources/` | Tracked first-party modules in the FES repository | Edit the owning module in a task worktree |
| `sources/misteross/cores/` | In-tree native cores, including MENU, splash, Pong, RAM test and the families not yet moved | Core owners |
| `sources/misteross/boards/de25nano/` | DE25 board shells, HDMI+PR personas, MiSTer shell and Quartus Pro producers | Board and core owners |
| `out/dev/<task>/` | FES task worktree containing every module | Yes, within the assigned scope |
| `out/work/` | Builder-managed committed FES snapshots; commands run in module subdirectories | Do not edit |
| `out/<profile>/` | Published host/clean-image artifacts and receipts | Generated outputs |
| `out/native-integration-dev/development/` | Separate incremental diagnostic outputs | Generated outputs |
| `scripts/test_changed.py` | Affected software tests and consumer closure | FES development tooling |
| `scripts/generate.py` | Mapped contract generation and fixture copies | FES generation tooling |
| `config/source-imports.toml` | Original URLs, gitlinks, imported commits and trees | Historical import provenance |
| `docs/` | Current guides and dated validation evidence | Keep current instructions distinct from history |
| `docs/ops/` | Shared kits, kit provisioning, GPUs, Quartus, Verilator, timing and media runbooks | With ops-rule changes |

`out/` is ignored by Git. Shared compiler and functional-artifact caches default
to the primary FES checkout's `out/cache` (override with absolute `FES_CACHE_ROOT`).
Buildroot's large compiled outputs also live in Docker volumes, so deleting a
published image does not remove its compiler cache.
Do not use blanket cleanup such as deleting all of `out/`: `out/dev/` can contain
uncommitted worker source changes. Inspect the specific generated output or
recorded cache volume before removing it.

## In-tree native cores

`sources/misteross/cores/` has one directory per native family that has not
moved to its own repository. The Spectrum, the Atari ST and the ZX81 have moved
([how a family moves](native-core-repos.md)).

`fes-common` is not a core. It holds the CPUs and other parts that several
cores share, and it depends on nothing else in fes. A new general-purpose CPU
starts there.

DE25 board directories under `sources/misteross/boards/de25nano/` include
`hdmi_pr_shell`, `mister_shell`, `c64`, `pcxt`, `pc386`,
`pcp5`, `ramtest`, `cdi`, `dreamcast` and the shared scanout/HPS/machine trees.

## Terms used in the guides

- **Module:** a first-party source directory tracked in the FES commit.
- **Pin / gitlink:** historical internal component selection, or an external
  dependency selection; imported modules no longer need internal gitlinks.
  Current core pins live in `config/cores.toml`.
- **Family:** the set of core ids that share an owned directory. ADR 0013
  moves each family to `fes-system/fes-<family>`.
- **Profile:** the TOML selection of the active native integration build settings.
- **Worktree:** another FES checkout with its own branch, index and module files,
  sharing the FES Git history.
- **RBF:** the binary FPGA configuration loaded by the runtime.
- **Bundle:** an RBF plus provenance describing its source and build recipe.
- **Core package:** a closed manifest and RBF with a content-derived immutable package ID. Formats 3 and 4 additionally seal a ROM map; the target links selected ROMs and optional expansions before download.
- **Selection record:** the normalized description of the core installed in an
  image, including its origin and hash.
- **Snapshot:** a disposable checkout of the real selected FES commit, retaining
  its Git identity and module-relative paths for existing build commands.
- **Receipt:** input fingerprint and output hashes used to detect stale or
  changed artifacts; it does not itself prove hardware behavior.
- **Cold two-pass build:** two independent image builds used to check matching
  results. An incremental build retains compiled work and has different evidence.
- **Artifact:** a named, OS/arch-specific output (host binary, agent, runtime,
  rootfs, core, ABI snapshot) identified by digest or commit, not by “whatever
  is in this checkout”. See [artifact identities](artifacts.md).
- **Persona:** a hot-swappable core bitstream loaded into the DE25 HDMI+PR
  shell without rebuilding the persistent HDMI static shell.

For boundary decisions and shared-definition changes, use
[component boundaries](component-boundaries.md). For practical assignments, use
[the agent workflow](agent-workflow.md).
