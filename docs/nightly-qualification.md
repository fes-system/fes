# Nightly core qualification

The qualification job runs in the distribution repository's nightly
(fes-system/fes-distribution, `.github/workflows/nightly.yml`). It takes the
fes commit the distribution pins once fes's own
[nightly workflow](../.github/workflows/nightly.yml) at that commit has passed
the full-tier plan and FPGA producer checks. It uses the protected main runner environment. A missed night leaves the
previous selections readable.

## From the distribution repository

[ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md) moves the pins,
catalog spec and this qualification job to `fes-system/fes-distribution`.
Its nightly runs fes's own scripts in a clean fes checkout at the fes commit
it pins (`config/fes.toml`), with `FES_DISTRIBUTION` naming its own checkout:
`scripts/cores.py` then reads `config/cores.toml` and `nightly_catalog.py`
the catalog spec from there. fes's nightly keeps running fes's regression;
`scripts.nightly_simulations --fes-run` takes the fpga-simulation rows from
fes's nightly at the pinned commit, the long simulations from fes's main and
the native-simulation rows from the distribution run. The receipt's `run_url`
is the distribution run and `fes_run_url` the fes run; the kit worker checks
that the distribution commit pins the main it tests.

## Native family builds

Pinned native family repositories ([ADR 0013](adr/0013-native-cores-in-family-repositories.md),
[native core repositories](native-core-repos.md)) run their own full
simulations on assembled trees (#669) and the farm builds their cores from
those trees (#668).

- `native-plan` runs `python3 scripts/native_core.py simulations`. It reads
  each family's `fes/core.toml` at its pin in `config/cores.toml`
  (`origin = "native"`). A plan failure leaves the families out of the
  receipt, which holds their cells back.
- `native-simulation (<simulation>, <target>)` needs `regression` and
  `native-plan`. It runs only when the plan succeeds and the matrix is not
  `[]`. Each job assembles the family at its pin
  (`scripts/native_core.py assemble`) and runs the full target in the
  assembled tree with the pinned Verilator from the regression.
- `qualification` needs `regression`, `native-plan` and
  `native-simulation`. It passes the plan matrix as `NATIVE_MATRIX` into
  `scripts.nightly_simulations --native-matrix`.
- `report` treats a `native-plan` or `native-simulation` failure as a
  nightly regression.

No native family is pinned in this repository's `config/cores.toml`. The
Spectrum has left the tree and is pinned in fes-distribution instead, once its
fes pin has passed the removal. Without a pinned family,
`native-plan` writes `matrix=[]` and the `native-simulation` jobs are
skipped.

## When a core is rebuilt

Cores are applications on the FES OS (Deano, 2026-12-06). A cell's built
package stays in use, and is never rebuilt just because main moved, until
one of these holds (`scripts/core_ownership.py`):

* Something the core owns changed between the commit its package was built
  from and tonight's SHA: the paths in
  [config/core-ownership.toml](../config/core-ownership.toml), its producer
  script and toolchain lock, or its recipe entry. Documentation, test benches
  and `signoff_bases.py` review tables inside those paths do not count: no
  build reads the first two as design input, and the tables pin shared files'
  digests, so any shared change edits them. The next build checks its findings
  against the current table.
* The platform no longer offers an interface the package declares at the same
  major version: its ABI, its interfaces and fabric contracts, or its target
  programming profile (`sources/mister-packages/packages`). Interfaces with
  no contract there are listed with their major in
  [config/core-interfaces.toml](../config/core-interfaces.toml). A minor bump
  stays compatible and rebuilds nothing. A freshly built package that declares
  an interface neither place offers fails its cell before any kit run, because
  it would otherwise rebuild every night.
* Someone asks: dispatch the nightly with `rebuild` set to cells such as
  `de10-nano/fes.pong`, or run with `--rebuild BOARD/CORE`.

A MiSTer port ([ADR 0011](adr/0011-mister-ports-as-forks.md)) is a DE25 cell
whose recipe comes from its row in [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml):
the generic producer
`sources/misteross/boards/de25nano/producers/build_mister_port_package.py`
with the fork and pinned commit as producer options. A moved pin is a new
recipe, so the cell is stale; the port owns no paths in
`core-ownership.toml`, only the board's Quartus lock. A change to the generic
producer reaches a port at its next build; ask for a rebuild when a fix there
must reach ports sooner. Its
package declares `fes.mister-shell`, so a major bump of the DE25 MiSTer shell
rebuilds every port and a minor bump rebuilds none. The producer fetches the
fork into the shared cache, refuses a pin that is not on the fork's `fes`
branch, exports the pinned commit without upstream `sys/`, and refuses a
port whose committed `fes/licenses.json` is stale or fails the licence gate
(`sources/misteross/scripts/port_licenses.py`). The nightly catalog takes a
qualified port's row from the fork's `fes/port.toml` at the pin
(`scripts/cores.py`), never from `official.toml`; main CI fetches and checks
every pin when the registry changes.

Shared RTL, generators and board infrastructure behave like a statically
linked library: a change there reaches a core the next time that core is
built. The nightly still runs every core's full simulations, and a failure
files the nightly regression issue, so breakage is flagged without rebuilding
or withdrawing any package.

Provenance is the repository and the commit a package was built from; the
rebuild decision needs no per-file hashes. The build identity is that commit
plus the recipe. The acceptance key adds the HIL requirements (kits,
registered check, worker and smoke adapters): a change there re-runs
acceptance on the package already built and asks the farm for a new verdict,
with no Quartus or nextpnr run. When the package's own commit predates the
current worker, adapters or checker, its request names the newest commit that
changed them as `policy_main`, and the kit runs those executables against the
old bytes. On a DE25 the smoke steps every core shares, such as
`config/de25-conformance.json`, count for `policy_main` too, but not for the
acceptance key: changing them re-tests no qualified package, and a package that
still needs its kit test gets the corrected steps. A byte-identical rebuild
reuses the package an earlier main sealed, and that package records the earlier main as its build revision. Its request
names that revision as `package_revision` (an ancestor of `main`), and the
smoke checks the package against it.

A native family package records the assembled tree as its producer.
Its kit request takes both the FES main revision and the distribution
commit from the simulation receipt staged with the package. A pending
request keeps its identity across unrelated nightly updates. A change
to the kit checks can select a newer `policy_main` while keeping the
same package and simulation evidence.

A DE25 kit runs the host and kit software of `policy_main` (`main` when the
request names none), not those of the package's own commit. That is what a user
runs the package with, and a fault fixed in newer kit software cannot fail an
older package. The result records the commit as `software_revision`.

Simulation results gate only cells being rebuilt. The job records every
simulation family's result from the run (`scripts/nightly_simulations.py`), and
a rebuild proceeds only when the families that core depends on passed
(`SIMULATION_FAMILIES` in `scripts/nightly_qualification.py`: its own family
plus the benches of shared units it compiles; an unlisted core needs every
family). The `de25-combined` family runs the runtime's DE25 clients, native and
AArch64, against the reference computer. No core contains that machine, so a
failure turns the nightly red but holds back no cell.
A held-back cell keeps its previous qualified object, and the
other cells qualify as usual. A later run's receipt for the same SHA replaces
a failing one, so a rerun can unblock held-back cells; a fully passing receipt
is kept.

Simulations of over an hour do not run in the nightly or on pull requests.
Each runs once on GitHub's machines, when a change to its inputs lands on main
(`.github/workflows/long-simulations.yml`, `scripts/long_simulations.py`), and
the receipt reports the newest run with the inputs of tonight's SHA:

| Simulation | Holds back |
| --- | --- |
| `pcxt-com`: a DOS program on the whole PC/XT | `fes.pcxt-dos` |

A result that is missing, unfinished or failed holds its cells back. Rerun the
failed job, or start the workflow by hand on main.

A rebuild runs the existing authenticated core-dev resolver at tonight's SHA.
Each preparation gets a private package cache. A pull request can have the
same design inputs as main but a different recorded revision. The build host
can share authenticated tools and downloads. Qualification checks the sealed
revision before staging, and a retry bypasses an older rejected PR candidate
without modifying it.
A prepared candidate survives a failed or delayed kit run, and later nights
keep qualifying that same candidate until something the core owns changes
again. Candidates enter the qualified store only after applicable hardware
acceptance. Initial startup builds every registered cell. Reading the contract
files needs PyYAML on the qualification runner.

## Configure the worker

The self-hosted `qualification` job runs only when the Actions
variable `FES_LOCAL_RUNNERS` is `true`. It is unset on fes-system/fes for now:
the local runners are not part of GitHub CI yet, so the nightly runs only the
GitHub-hosted regression and no core is qualified.

Use the repository variable `FES_QUALIFICATION_RUNNER` to select a provisioned
self-hosted runner label (default `fes-build`). Choose a worker with the
authenticated toolchains required for cache misses. Set the following Actions
environment variables for the protected runner:

| Variable | Value |
| --- | --- |
| `FES_QUALIFICATION_STORE` | Absolute persistent directory outside checkouts. The builder and acceptance workers require a trusted shared filesystem with atomic rename, fsync and flock. Release consumers need read access. |
| `FES_QUALIFICATION_CACHE` | Absolute producer cache holding the authenticated OSS and Quartus build inputs. Provision the normal GPU/Quartus leases and tool installations on the build worker. |
| `FES_QUALIFICATION_CONFIG` | Absolute path to the release owner's JSON configuration. |

Each named release specifies a board, an ordered scope including MENU and the
SHA-256 of its software release manifest. That manifest should identify the
exact OS, runtime, drivers and Tenfoot binaries. Separate Linux and experimental
embedded targets need separate identities and admission evidence. For example,
this is a single-machine development scope:

```json
{
  "releases": {
    "de10-zx81-dev": {
      "board": "de10-nano",
      "software_sha256": "<64 lowercase hex digits from the release>",
      "cores": ["fes.menu", "fes.zx81"]
    }
  }
}
```

For either Linux board's MENU-only bootstrap release, configure
`linux_bootstrap_artifacts` as a map from release name to the absolute path of
the existing bootstrap artifact directory. Set that release's `software_sha256`
to the digest of its input `artifacts.json`. The job validates the complete
artifact directory and runs the image packer's MENU admission check against
the actual ARM runtime. A compatible selection publishes automatically after
hardware qualification. Releases with playable cores use the whole-set
admission worker described below.

## Qualification and admission workers

The coordinator writes atomic `requests/<sha256>` JSON files. The filename
hashes the canonical `request` object (sorted compact JSON plus a newline).
Locations are supplied separately so the same evidence travels between hosts.
The store is a trusted release input. Limit write access to the farm and
release operators.

* Core requests identify the exact main SHA, board, input key, prepared receipt,
  package and archive. `locations.FES_NIGHTLY_PREPARED` names the staged input.
  Run the cell's applicable acceptance under its designated lease and verify
  the restore. Use A/B on DE10 and TRWU8J8G on DE25 Linux. DE10 pc386 cells
  get exact-artifact DE10 kit HIL like other tier-1 cells.
* Release requests contain the exact software identity, board and entire
  ordered package selection. The release worker checks those bytes against the
  platform runtime, required interfaces/drivers, linked companions and any
  coupled shell or firmware constraints together. Report PASS or INCOMPATIBLE
  for that tuple. An admission error or absent worker cannot qualify a set.

A worker can submit evidence asynchronously:

```sh
python3 scripts/nightly_qualification.py --store "$STORE" record \
  --verdict /path/to/verdict.json --evidence /path/to/retained-evidence
```

The verdict contains `request_sha256`, `evidence_sha256` (digest of the
supplied raw evidence) and `verdict`. For hardware PASS it also contains `kit`
and `restored: true`. A worker may replace a FAIL after rerunning the exact
request. The next nightly consumes the verdict. For synchronous operation,
configure optional absolute executables `accept` and `admit` in the same JSON.
They receive canonical request JSON on stdin, the store in `FES_NIGHTLY_STORE`,
and the prepared path for core requests in `FES_NIGHTLY_PREPARED`. They retain
the raw report in `evidence/<sha256>` and emit the same verdict JSON on stdout.
Exit zero with a bound verdict; reserve exit 3 on admission for an incompatible
set. The existing kit baseline/image timers do separate work. Keep their
recovery selections and credentials in their existing stores.

## Release consumption and retries

The job checkpoints individual cells. A failed route, HIL or unavailable
worker leaves its previous qualified object in place and reports a failing
nightly. Lander owns failed cells. A nightly failure is never a reason to
revert a merged PR. The coordinator checks complete board snapshots newest
first. It publishes the newest compatible complete set for each release and
keeps
historical immutable sets. Independent readers see complete generations.
Use the release's expected software digest to resolve once, then keep the
returned set identity in both OS and Tenfoot release evidence:

```sh
python3 scripts/nightly_qualification.py --store "$STORE" select \
  --release de10-zx81-dev --software-sha256 "$SOFTWARE_SHA256" \
  --catalog-output "$NEW_CATALOG_DIR"
```

The command verifies the selected objects and evidence and prints the immutable
set path. The optional catalog output uses the existing FogCast catalog
publisher for the selected playable cores. Each row's `prepared` path is
relative to the store. For MENU, use the sibling `menu-package/` directory and
the selection TOML named in `prepared.json` as the two MENU inputs to
[image artifact pack](image-artifacts.md). Preserve the existing software
bundle and image checks. A missing first baseline or an incompatible release
has no usable pointer for its software digest.

For a farm retry, check out the same tested main SHA and run the workflow's
`run --config ... --sha ...` command. The lock serializes writers, and an
older invocation cannot rewind a newer checkpoint. Pending cells, including
cells outside today's release scope, are visible in `state.json`. Retain the
objects, verdict evidence and sets used by supported releases and rollback.

Each build writes to `logs/<board>-<core>.log` in the store, replaced by that
cell's next build. The job log shows only the last lines of a failed build.

### Nightly catalog

Every cell's current qualified object is the official `nightly` channel
([ADR 0009](adr/0009-release-channels-and-cadence.md)).
`scripts/nightly_catalog.py` takes each cell with an `object` in
`state.json`, re-checks its tree identity, PASS evidence and package
identity, and publishes the rows of
[`config/catalog-v2/official.toml`](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/official.toml) that
have a qualified cell, pointed at that cell's archive. A qualified cell with
no official row (and not MENU) is reported as `unlisted` and left out. So is
the cell of a core whose recipe was deleted: while the live index still lists
that core, `stage` asks for `--drop`. Spec
metadata, such as `release_scope`, is unchanged, so held-back cores stay
held back.
An older DE10 pc386 object whose receipt says `kit: N/A` is not eligible.
The registered DE10 pc386 checker boots a pinned FreeDOS disk to its prompt
on the requested package and requires a verified restore before staging.
The worker builds a private FogCast client from the recorded policy revision,
checks that it accepts the exact package before claiming a kit, and records
the client revision and digest with the smoke evidence.
The PC/XT cells add a DOS program to their smoke:
`scripts/powerboat/nightly-pcxt-dos-smoke.py` boots the pinned FESCOM floppy,
types the program's name, presses the key it waits for and requires its
result and a new DOS prompt on the picture (HDMI on a DE10, the unscaled frame
API on a DE25).

The index is signed with the farm's nightly key, not the pinned key, and
kits accept it through the channel key certificate
([catalog README](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/README.md#nightly-channel-key)).
The key and certificate live on Powerboat in `~/.config/fes-catalog/`
(`nightly-signing.pem`, `nightly-channel-key/`), backed up on wizball at the
same path. The store lives on chip, so Powerboat mirrors the current objects
first:

```sh
python3 scripts/nightly_catalog.py mirror \
  --remote-store chip-30x0-ai-dev:.local/share/fes-qualification/store \
  --store ~/fes-scratch/nightly-catalog/store-mirror
python3 scripts/nightly_catalog.py stage --store ~/fes-scratch/nightly-catalog/store-mirror \
  --key ~/.config/fes-catalog/nightly-signing.pem \
  --channel-key ~/.config/fes-catalog/nightly-channel-key \
  --root-pubkey ~/.config/fes-catalog/official-signing.pub \
  --output ~/fes-scratch/nightly-catalog/staged/nightly-$(date -u +%Y%m%d)
```

`stage` builds the cores from the qualified cells and the kit software and
OS images from a history on Powerboat,
`~/.local/share/fes-catalog/nightly/{kit-software,os-images}`. It first reads
the live channel, checks its signature and copies every kit software bundle
and OS image listed there into the history, so an entry published by hand is
kept too.

Firmware comes only from explicit `[[firmware]]` entries in the official
distribution spec. Before staging, follow [ADR 0014](adr/0014-firmware-from-the-catalog.md).
The first entries need Deano's approval and a compatible reader on every
kit following the channel. Run from a clean checkout of the pushed FES pin
with `FES_DISTRIBUTION` pointing to the distribution checkout.
For each `dir = "generated-firmware/<id>"`, `stage` builds exactly the selected
[catalog objects](bundled-firmware.md#catalog-only-objects) in its temporary
directory using the recipes in `scripts/bundled_firmware.py`. A mismatched
`config/fes.toml` pin, unknown ID, duplicate ID or changed source stops the
build before signing. Run `python3 scripts/nightly_catalog.py check-firmware`
to check that build without contacting the live channel or using signing keys.
Other relative directories still name prepared inputs beside `official.toml`.
One declaration serves both board variants. The staging report lists the
verified archive digest for each published object. A spec without firmware
continues to omit the field.

`stage` protects every live core, kit software bundle, OS image, room,
theme, firmware object and starter game against accidental removal. Only a
bundle or image pushed out by newer ones of its platform may go. Some live
cores were published by hand after a kit trial, before the store had a
qualified cell for them. Until those cells qualify, publish by hand on top of
the live index. `--drop ROW` (for example `cores/de25_nano/mister.snes`)
removes a row on purpose. A dropped bundle or image stays out of later feeds;
a dropped core comes back while its cell is qualified, so also take its row
out of the official spec or its port pin. To retire a firmware object,
remove its declaration and pass `--drop firmware/<id>`.
`upload` repeats the check against the index that is
live at that moment and takes the same `--drop`.

A kit moves by itself to the kit software row with the latest `published_at`.
So `stage` and `upload` also refuse a new row unless its fes commit contains
the commits of the rows it follows on that board. Older software may be unable
to read core packages the kit has already installed. The check reads the
commit from the row's version and needs it in the checkout's git history.

A live core whose package changes is allowed and listed under `replaced`.
`stage` cannot tell which package is newer, so check there that no
hand-published core goes back to an older object.

Kit software reaches the history only after it passes kit smoke. For the
DE10, the auto-promoter promotes a bundle to the HIL baseline once it passes,
and `kit-software --baseline` keeps a copy (promotion builds are pruned). A
DE25 bundle has no such baseline, so keep it with its passing kit test
record, a JSON object with `"result": "PASS"`, the `platform`, the
`bundle_id` and the bundle's `bundle_sha256`:

```sh
python3 scripts/nightly_catalog.py kit-software --baseline ~/lander-hilq/current.json
python3 scripts/nightly_catalog.py kit-software --bundle bundle.tar --evidence KIT-TEST.json
```

`stage` publishes the newest ten kept bundles of each platform as
`kit_software` entries. A kit moves forward on its own only from an entry the
index still lists ([kit software releases](kit-software-releases.md)). Each
bundle is built over one base image, so kits on another base image download
it, find it is not for them and pass over it. The entries carry no
`base_contract` yet.

OS images reach nightly only after a kit test of that exact image
([ADR 0012](adr/0012-os-images-follow-update-channels.md)). Write the
image's descriptor with `fes-catalog-publish os-image` (`--linux-release`
for an appliance release directory, `--fesos-fit` for a dual-boot FIT),
then keep the image with the passing kit test record:

```sh
python3 scripts/nightly_catalog.py os-image --descriptor DESCRIPTOR.json --payload IMAGE \
  --evidence KIT-TEST.json
```

The kit test record is a JSON object with `"result": "PASS"`, the
`platform` and the payload's `image_sha256`; any other record, or a second
image under a version already kept, is refused. `stage` publishes the newest three images of each platform (`de10-nano.linux`,
`de25-nano.linux`, `de25-nano.fesos`). A kit updates on its own only from an
older image the index still lists.

For `de25-nano.fesos`, [`scripts/powerboat/nightly-fesos.py`](../scripts/powerboat/nightly-fesos.py)
automates the build, Contract 5 kit test, descriptor generation, and history
admission:

```sh
python3 scripts/powerboat/nightly-fesos.py plan
python3 scripts/powerboat/nightly-fesos.py run
```

`plan` inspects `origin/main` against the newest `de25-nano.fesos` entry in
`~/.local/share/fes-catalog/nightly/os-images/entries.json` and reports
`qualify` when no entry exists yet or when FesOS-affecting paths changed.
`run` builds `UPLOAD.BIN` via `build-de25-fesos.sh`, claims a serial-attached
DE25 kit through `de25_pool.py --needs-video no --needs-serial --wait --run`
(without `--kit`), requires all 8 Contract 5 surfaces and `restore_verified: true`
in `verdict.json`, writes the `fes.os-image` descriptor via
`fes-catalog-publish os-image --fesos-fit`, admits the image via
`nightly_catalog.add_os_image()`, and removes large build outputs while
retaining logs, `verdict.json`, descriptor, and evidence. It enforces a
single-flight lock, `>=30 GiB` free disk, `OWNER` files, and a 2-FAIL latch per
head. Powerboat adoption requires installing the script beside
`build-de25-fesos.sh`, `hil-de25-fesos.sh`, `de25_pool.py`, and
`verify_fesos_2b.py`, staging `FESOS_INPUTS_DIR`, and enabling a periodic
systemd user timer.

`stage` verifies the feed against the pinned key through the certificate
(`verify --delegated --check-blobs`) and prints the index digest and the
cells, firmware, kit software and OS images it published.
`upload --feed DIR --host HOST` copies a staged feed to
a new `generations/nightly-gen-*` directory on the catalog origin and
switches `v2/nightly` to it. Blobs are append-only: the new generation also
hard-links every blob of the previous one, so a kit still holding the
previous index can download its archives from `v2/nightly/blobs/`. The
previous generation stays for rollback. Before the
first upload, widen the origin's Caddy `@index` matcher to
`^/v2/[^/]+/(index|channel-key)\.json(\.sig)?$` so the certificate is served
`no-cache` like the index. Upload only from a host that already trusts the
origin's SSH host key.

### Experimental cores

The experimental cores feed (ADR 0017) is a second catalog, publisher
`org.fes.experimental`, at `v2/experimental-cores`. A core reaches it as soon
as a commit on its published branch builds and passes timing and seal: no pin
PR, nightly run or kit test. It lists DE25 cores only.

[`scripts/experimental_cores.py`](../scripts/experimental_cores.py) runs on
Powerboat from a systemd user timer at 00:00, 06:00, 12:00 and 18:00. A pass
that starts sooner than five hours after the last one finished exits without
building, so a leftover short-interval timer cannot run the job nonstop. Each
pass reads the head of every repository in `config/cores.toml` (a port's `fes`
branch, a family's `main`) and the files each core still in fes owns. It builds
every core whose commit or inputs moved, two at a time, with the nightly's own
build step, and publishes each as it finishes. Each DE25 build goes through
`quartus_jobs.py remote --host auto` (fes-hetzner preferred when it can take
the job); the producer on that host uses the Verilator queue when it needs
Verilator. Each core is sealed in its own job, so one seal does not rebuild
another. A commit that nightly already lists is not built again. A core whose
last result is for the same commit and inputs is not built again. A fresh push
goes first. A core that fails keeps its last build in the feed. The failure is
recorded for that commit and those inputs and is not tried again until they
change. A clearly transient infrastructure error (host, network, disk or
queue) may be retried once in the same pass. `--retry CORE` asks for
another try, and `--force` runs inside the minimum gap. A row takes
`release_scope = "v2"`, so an installed core shows on Home even when nightly
holds it back.

The feed carries no firmware entries. A core installed only from here needs its
firmware file added by hand.

Everything lives in `~/.local/share/fes-catalog/experimental`: `state.json`
(what is built, what failed and why), `builds/`, `logs/<core>.log`, and clones
of fes and fes-distribution that follow `main`. Don't clean it up: without
`state.json` an upload refuses to drop the rows that are live. The origin keeps
the newest three generations of this feed.

```sh
job=~/.local/share/fes-catalog/experimental/fes/scripts/powerboat/experimental-cores.sh
$job --dry-run               # what the next pass would build
$job --retry mister.nes      # try a core again after a recorded failure
$job --force                 # run now, inside the five-hour gap
journalctl --user -u fes-experimental-cores
systemctl --user stop fes-experimental-cores.timer   # pause it
```

To install it:

1. Make `~/.config/fes-catalog/experimental` with the feed's own key as
   `signing.pem`, and `channel-key.json` with its `.sig` from
   `fes-catalog-publish channel-key --source-id org.fes.experimental --channel experimental`.
2. Clone fes to `~/.local/share/fes-catalog/experimental/fes` and put an
   `OWNER` file beside the clone.
3. Run the script once with `--dry-run`.
4. Copy the two units from
   [`scripts/powerboat/systemd`](../scripts/powerboat/systemd) to
   `~/.config/systemd/user` and enable `fes-experimental-cores.timer`.
   After a timer change, copy `fes-experimental-cores.timer` and
   `fes-experimental-cores.service` again, then
   `systemctl --user daemon-reload` and
   `systemctl --user restart fes-experimental-cores.timer`. The job's fes
   clone follows `main` on the next pass, so the Python change lands without
   a separate install; the timer unit does not.

### Powerboat and chip deployment

The chip build runner keeps the persistent store at
`~/.local/share/fes-qualification/store`. Its protected config selects
`bin/nightly-kit-client.py` for `accept` and `bin/nightly-release-admit.py`
for `admit`, using absolute paths under that same parent directory. The client
submits a request digest to Powerboat over SSH. Powerboat fetches the named
request and sealed inputs from chip, checks the frozen main and Actions run,
then calls the existing HILQ driver. Both hosts require batch-mode SSH to
their configured peer. Powerboat also needs read access to the repository's
Actions runs through `gh`.

Install the two client-side executables from `scripts/powerboat/` on chip.
On Powerboat install `nightly-kit-launch.py` at the client's SSH entry point,
`~/.local/share/fes-qualification/bin/nightly-kit-worker.py`. For each request
the launcher checks the binding and main ancestry, then loads the worker,
receipt validator and smoke adapters from a private checkout of that SHA.
A request from the distribution's nightly also names its distribution commit.
The launcher checks fes-system/fes-distribution out at that commit and sets
`FES_DISTRIBUTION` to it before anything reads a recipe, so the kit sees the
same pins the farm built. The worker refuses a request whose simulation
receipt names another distribution commit.
HILQ owns the kit claims and restore.
A `DE10` requirement expands to B then A; the worker checks their ledgers
every 60 seconds (`FES_NIGHTLY_KIT_POLL_SECONDS`) until one is free. Every
DE25 cell takes a ticket in the `scripts/powerboat/de25_pool.py` FIFO queue it
shares with PR runs, and the pool picks the kit, claims it and releases it. A
cell that needs physical HDMI gets the kit the capture switch points at (J8G
unless `DE25_HDMI_SWITCH` says otherwise); network-video and no-video cells
can run on any eligible kit. `hil.video` set to `false` marks a no-video cell.
A request may name one kit (`D25` or `TRWU8J8G`, `CBL` or `TRWU8CBL`, a
joined kit's short name or `NET` serial, `A`, `B`); the pool refuses a
named DE25 kit that cannot do the cell's video. The live DE25 list is in
[Shared kits and Powerboat](ops/shared-kits-and-powerboat.md). A
digest-specific run directory retains the raw kit evidence and verified sealed
package for retries.

One DE10 core and two DE25 cores build at once. DE10 builds share the farm's
checkout, so they take turns. A DE25 build runs through
`sources/misteross/scripts/quartus_jobs.py remote`, which picks a local Quartus
host with a free Pro slot, builds there in a checkout of its own and copies the
package back. Two builds leave one of the three local Pro slots to pull
requests, and the paid cloud host is never used. A DE25 build that has not
finished 9 hours after it started waiting for a slot fails for the night.

Each finished package goes to its board's kit line while other cores build:
one DE10 test at a time, two for DE25. The batch starts no build after 20 hours and stops waiting for kits after 22, so
releases are published before the job's 24-hour limit. Unfinished cells carry
on the next night from their built package.

A cell waits up to 8 hours for a kit. Set `FES_NIGHTLY_KIT_WAIT_SECONDS` to
change that (`0` disables waiting). After that it fails with
`designated kits unavailable`. A cell also fails when its kit run does not
start 3 times on DE25 or 30 times on DE10. The farm stops waiting for a verdict
after 12 hours; the worker finishes anyway and the next nightly reads its
result. The launcher loads worker
and adapter changes from the requested main or policy revision for each run.
Only launcher changes require reinstalling `nightly-kit-launch.py` at the SSH
entry point; preserve Powerboat's site-specific configuration when doing so.
Two failed attempts hold the candidate for investigation.

For the configured DE10 MENU and ZX81 development release, place the checked
bootstrap under `software/<artifacts.json sha256>` alongside the store.
The admission worker validates MENU with the release runtime, builds the
FogCast catalog and checks whether the playable kit smoke used all six
selected software binaries, the running runtime and Tenfoot, and the same
MENU firmware. Exit 4 leaves a release awaiting matched evidence and lets
the coordinator consider earlier complete sets. The release owner may also
submit an exact request-bound verdict using `record` after a separate
release-matched kit run. The bootstrap-only release uses its existing
Linux MENU admission path.

Admission and `select --catalog-output` use the same private
[ZX81 development catalog](../config/de10-zx81-release.toml). The worker reads
the family pin from the qualified object and verifies the prepared archive
against that pin. The family recipe lives in the assembled tree. Updating the
worker requires updating the installed release adapter on the build runner.

For an operator-approved correction to a kit gate, run
`retry-staged --request OLD_KIT_REQUEST_SHA256 --config /absolute/releases.json`
with the protected store and a clean checkout of the corrected policy from main.
It validates the original request against its staged files and spools a distinct request with a
`replaces` reference. The launcher loads receipt validation from the original
artifact `main` and the worker, smoke adapters and registered checker from
the replacement’s `policy_main`. Both revisions must be in protected main
history, with the artifact revision an ancestor of the policy. Exit 4 identifies
the replacement waiting for hardware.
Run its registered check on the designated kit, restore the baseline and import
the exact request-bound evidence with `record`. Repeat `retry-staged` to promote
the retained bytes under the corrected gate. The store checkpoint must still
match the staged main. DE10 MENU acceptance uses the image's booted idle MENU,
both installed member digests, the runtime process arguments and visible HDMI.
