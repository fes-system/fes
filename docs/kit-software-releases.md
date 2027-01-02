# Kit software releases

Kit software is one immutable release containing the target agent, native
runtime, kit launcher and tenfoot launcher, plus their selected application
assets. The base OS owns the stable `fes-kit-software` supervisor. Installing a
release leaves the running services alone. Explicit activation queues a change
for the next released, idle kit boundary and persists that intent across reboot.

This path requires the supporting base image and an existing FESDATA3 ext4
volume. Adopting that image is an appliance update. Software installation never
creates or formats a partition. Core packages remain in their separate library;
installing or activating software does not rewrite their selections or settings.

## Activation and recovery flow

```mermaid
flowchart TD
  Install["Install immutable bundle\n(cmd/fes-software -> FESDATA3;\nrunning services untouched)"]
  Queue["Queue activation\n(POST /v1/kit/software/activate;\npersisted across reboot)"]
  Wait["Wait for released, idle boundary\n(active play/lease keeps running;\nnew claims wait behind activation)"]
  Maint["Enter target maintenance &\nstop old service group (proven exit)"]
  Start["Start candidate bundle\n(mister-runtime, mister-agent,\nfogcast-kit host, fogcast-tenfoot)"]
  Ready{"Agent + runtime idle, host/catalog &\nlauncher ready for 10 s\n(within 3 min budget)?"}
  Accept["Accepted & persistent\n(survives reboot;\nhost/tenfoot restart alone on exit)"]
  Recover["Supervisor recovery / backoff\n(or explicit select-factory /\nrollback to retained bundle)"]

  Install --> Queue --> Wait --> Maint --> Start --> Ready
  Ready -->|"Yes"| Accept
  Ready -->|"No"| Recover
```

## Prepare a bundle

For ordinary updates, use the [parent build command](#build-an-update-without-rebuilding-the-os)
to compile and package the complete software release from committed sources.

The producer is `sources/FogCast/cmd/fes-kit-bundle`. Its metadata declares the
board, architecture, required base contract, interface versions, including the
[menu interfaces](#image-compatibility) its runtime admits, and provenance.
Its payload includes `bin/mister-agent`, `bin/mister-runtime`,
`bin/fogcast-tenfoot` and the required assets beneath `share/`, including the
[fes-window kernel driver](../image/kernel/fes-window/README.md) at
`share/fes-window/` that the runtime loads on start. It also carries
the `bin/fogcast-kit` stub, which answers `--print-kit-ui` with `tenfoot` for
bases whose supervisor still probes it. The pack command
fills the closed file inventory with sizes, executable modes and SHA-256 digests.
A deterministic tar retains `manifest.json` and those exact members. Release
identity covers the complete canonical manifest, including its file digests.

From `sources/FogCast`:

```sh
go run ./cmd/fes-kit-bundle pack --manifest /absolute/path/release.json \
  --root /absolute/path/payload --output /absolute/path/kit-software.tar
go run ./cmd/fes-kit-bundle inspect --bundle /absolute/path/kit-software.tar
```

The supervisor verifies the installed bundle against the active base contract
and the image's menu requirements. Equal host and kit Git revisions are not
required. Retained earlier bundles are recovery inputs subject to the same
checks.

## Software base ABI targets

The bundle ABI validator accepts the existing DE10 `armv7` ELF32/EABI target
and DE25 `aarch64` ELF64 target. Update validation selects the board from the
already verified base contract and checks every executable and base library
against that board's ELF architecture. That includes the optional pc386 native
capture helper in updates for either board. A DE25 base must contain the exact
regular `/etc/fes-board` identity file. Its architecture participates in the
ABI digest, so equal symbol inventories on the two architectures produce
different contracts. Both targets include the local-host supervisor invocation
in the v2 ABI contract.

Only ELF objects contribute runtime-library interfaces. GNU linker scripts
and debugger helpers that also match `*.so*` are excluded; a dynamic dependency
on an excluded file is unresolved and refused. Library/symbol closure and the
existing ban on embedded runtime search paths apply to both targets.

The factory assembler also accepts explicit `--board de25-nano`. It validates
AArch64 executables and the base ELF closure, seals the same immutable bundle
and menu requirements, and rejects a DE10 window-driver input. DE25 uses its
built-in DMA owner. DE10 keeps its required versioned window module. The
selected MENU package must target the chosen board before bundle assembly;
the runtime's interface records cover both board-specific contracts. The
standalone cross-build producer accepts explicit DE25 selection with a retained
headless-image or managed-base SDK. A managed SDK is authenticated against its
actual Git producer, allowing later software changes to reuse the immutable
base. It checks the complete artifact set, current kernel policy, board, configuration and
archive, then extracts and relocates a private copy in the matched builder.
The base's own kernel is checked against the driver sources of that producer.
A later change to those sources leaves the base usable here, because a software
update puts no kernel on a kit; assembling an image still needs a kernel built
from the selected source.
Go targets ARM64 v8.0 while the pack helper stays on amd64. DE25 builds no
window module. Complete image/bootstrap wiring, physical runtime/MENU binding
and an actual managed update remain integration work. No daemon admission or
supervisor compatibility rule is relaxed by this change.

The base-image platform producer also builds the stable software supervisor
and Bluetooth helper with explicit `aarch64` selection. Their ELF validator
requires ELF64/AArch64, an executable entry in a load segment and no dynamic
loader; ARMv7 remains an explicit separate target. This adds build support for
those base services, without changing appliance release board admission or
the current ARMv7 boot-selector recipe.

## Image compatibility

A bundle runs only on a base image it fits. Board, architecture, base ELF
contract and the base interfaces must match exactly. The image also records
the interfaces its sealed menu package declares in the `requires` object of
`/etc/fes/software-base.json`, as `menu.<interface>` keys with `major.minor`
values. The runtime counts every interface the menu declares, so optional ones
are required too. Beside its base interfaces, a bundle manifest lists the
`menu.<interface>` versions its runtime admits. The packer reads them from the
runtime binary's `.fes_menu_interfaces` section, which
`sources/libmister-runtime/src/native/menu_admission.hpp` defines next to
`CheckMenu`. A bundle accepts a required interface when it lists the same major
version and at least the required minor, except DE25 allocated scanout, which
requires the exact minor. Scanout1.3 also adds its exact cohort to the DE25 base
ABI identity, so an older immutable supervisor refuses the newer-only runtime
before its older additive minor rule could admit it. DE10 identity and other
interface rules are unchanged. The image build fails when its own factory
runtime does not accept its menu.

A scanout1.2-to1.3 transition requires a coherent new DE25 factory image,
matching kernel, MENU/ordinary-core packages and runtime. A1.3-only software
bundle cannot be prepared against the old1.2 base; there is no assumed bridge
bundle or software-before-image route. The existing boot resolver retains an
incompatible durable selection and its generation, holds it back and starts
the new image's matching factory. The reverse image transition likewise uses
that image's factory. These are source-tested resolver rules; actual image
update admission and native fallback must be verified with the newly built
artifacts before selecting a deployment path. A refused update must not be
bypassed or relabelled as successful factory fallback.

The base contract includes both the system-library ABI and the supervisor's
launcher invocation ABI. The local-host launcher uses the v2 contract; an older
v1 image holds back a v2 selection and starts its own factory software, and a
v2 image likewise holds back a v1 selection. This prevents an old supervisor
from starting a launcher with arguments it no longer accepts.

A bundle advertises `kit-host` for the supervised host and
`kit-launcher-host` for Tenfoot's local-host mode. The current image requires
both at version 1.0 in `software-base.json`, so a bundle without either is
rejected before selection. The image's factory bundle provides both.

The base image's supervisor checks this at install, activation, boot and
recovery:

- Install and activation refuse a bundle the image cannot run.
- At boot and in recovery, a selection the image cannot run is held back. The
  image's own factory software starts in its place instead of blocking. The
  selection stays recorded for an image that can run it, and
  `GET /v1/kit/software` reports `held_back` and `held_back_reason`. A
  selection built for another base contract is held back the same way after
  an image change.
- A queued activation of such a bundle never starts it and spends no
  recovery attempt. It completes as `recovered` with a `held back:` reason and
  leaves the running group alone. If the factory software is still running
  after an image change, the selection starts first while the request stays
  queued, so an interrupted start leaves the next boot to start it. Only a
  selection that then fails to start blocks.

Running the factory software in place of a held-back selection is a deliberate
exception to the no-fallbacks rule in `AGENTS.md`, approved by Deano on
2026-10-22.

### Software before the image

Change software first. Before an image update, install and activate a bundle
that both the running image and the new image accept, normally one built from
the new image's sources. `fes-update --action update` reads the new image's
`/etc/fes/software-base.json` before uploading anything. It refuses the image
when the kit's selected bundle does not accept every interface that image
requires. A new base contract cannot go first, because no bundle installs on
the old base and runs on the new one. In that case `fes-update` reports that
the image will hold the selection back and continues; the image runs its
factory software until you activate a bundle built for it. Returning to an
older image needs no reordering while the selected bundle still accepts that
image's menu, as a newer bundle normally does.

## Install and queue activation

Use the existing private FogCast host configuration and its recorded target ID.
The operator client verifies that target before sending a mutation:

```sh
go run ./cmd/fes-software --config /absolute/path/config.toml --action status
go run ./cmd/fes-software --config /absolute/path/config.toml --action list
go run ./cmd/fes-software --config /absolute/path/config.toml --action install \
  --bundle /absolute/path/kit-software.tar
go run ./cmd/fes-software --config /absolute/path/config.toml --action activate \
  --candidate INSTALLED_BUNDLE_ID --requester agent-task
```

Installation publishes the complete immutable bundle and returns its identity.
It does not select that bundle. Activation returns the durable operation status;
a queued response does not mean the services have restarted. The client prints
the generated operation ID before sending the request. Supply `--request-id` to
retain an explicitly chosen 64-character lowercase hexadecimal ID.

Activation and cancellation include an expected state generation. By default the
client reads that generation once before the mutation. `--expected-generation N`
uses an explicitly reviewed value. A competing operation returns a conflict;
inspect status rather than replace another agent's request.

```sh
go run ./cmd/fes-software --config /absolute/path/config.toml --action cancel \
  --request-id PENDING_OPERATION_ID --expected-generation N
```

Queued operations can be cancelled as above. A blocked activation can also be
cancelled when the recorded selection is incompatible with this image and the
image's factory group is active, healthy and idle under the exact failed
maintenance reservation. The supervisor then records the factory as selected
and releases that same reservation; it does not bypass bundle compatibility or
clear the lease directly. Status records this outcome as `recovered` because the
factory group was proved healthy; its reason identifies the operator
cancellation. If the compatible group cannot be proved, use the local recovery
actions below.
Mutations are sent once. If a response is lost, inspect status and the release
inventory before repeating it. A matching completed receipt identifies the
outcome; a newer generation rejects stale changes. The supervisor keeps the
receipts of the current generation and of the 64 newest older generations, and
the unreleased completion's. A replay of an older operation is refused as a
conflict. Its ID is forgotten, so always send a fresh request ID. The client dials with a
10 second connect timeout and keeps `--timeout` (15 minutes by default) as
the whole-operation deadline. After the request body is written it waits at
most five minutes for response headers. Health, status, and list retry a
network failure up to three times, and each of those reads fails within
30 seconds. Install, activate, and cancel are not retried. A kit that still
does not answer reports that it is not ready.

## Old releases

The supervisor deletes installed releases that nothing can return to. It keeps:

- the running release, the current selection and the previous one;
- the last five different releases that were accepted, counting those two, as
  far back as the receipt ledger goes (about 64 activations);
- the factory release of the running image;
- the three newest installs, so a bundle can be installed now and activated
  later;
- the factory release that wrote each retained catalog snapshot, because
  restoring that snapshot needs its helper.

It deletes one release per second, and only while no core runs and no
activation is pending or unreleased. It starts after the supervisor starts and
again after each accepted activation. An error is logged, and the cleanup waits
for the next of those two moments. A deleted release can be installed again
from its bundle.

A script that returns a kit to a release must read that release from the kit's
selection when it starts, or install the bundle again before it activates it.

The cleanup is part of the OS-owned supervisor, so a kit gets it with an OS
image, not with a kit software bundle.

## Install from the catalog

A kit whose software the supervisor manages also follows its update channel
(Settings > Updates > Update channel, Stable or Nightly). Tenfoot reads the `kit_software` entries
of the official catalog sources only; a community source never supplies kit
software. It matches an entry's `platform` to the board of the running release
(`de10-nano`, `de25-nano`) and takes the newest entry by `published_at` that
the base image can run. The running release is the active bundle: after an
image update the supervisor runs the new image's factory release and holds back
a selection built for the old base, so Tenfoot plans for the new base. A
bundle's base contract names the exact base image, so
an entry may carry the manifest's `base_contract`; Tenfoot passes over an entry
for another contract. Without that field it learns the contract from the
downloaded bundle, refuses a bundle for another base before sending it to the
kit, and passes over that entry until it restarts. Kits before this release
reject unknown index fields, so the publisher writes `base_contract` only once
every kit runs a release that reads it.

Installing an entry downloads the bundle, checks its SHA-256 and size against
the signed index, and checks that the bundle's release ID and board match the
entry. It then sends the bundle through the kit host
(`POST /api/v1/kit/software/releases`, with the expected ID in
`X-FES-Kit-Software-ID`) and queues the switch
(`POST /api/v1/kit/software/activate`). The supervisor still refuses a bundle the
base image cannot run, switches only at the next idle boundary, and recovers
from a release that fails its start check, exactly as for an operator install.

Tenfoot checks soon after it starts and then hourly. It installs without asking
only when the switch moves the kit forward along its channel: the kit runs its
base image's factory release (`factory-` version), or an older entry of the same
channel. It never repeats an entry the supervisor recovered from or that was
cancelled. Any other newer entry, for example after an operator installed a
bundle by hand or after a channel change, waits in Settings > Updates >
Kit software, where Select installs it. Activations from the catalog record the
requester `catalog-updater` (Select) or `catalog-updater-auto`.

A kit with the file `/media/fat/fogcast/pool-updates` takes neither software nor
an OS image by itself; Settings still installs both. The shared DE25 test kits
have it, because only the
[test pool's updater](ops/kit-provisioning.md#de25-test-kits-follow-main) moves
them. A test of automatic updates must remove the file and put it back.

## Activation and recovery

Queueing does not stop, take over or expire the current owner's session. That
owner can continue playing and renewing its lease. A soft Stop that retains the
lease still owns the kit; use ordinary explicit Stop/release to expose an idle
boundary. Once released cleanup finishes, the queued operation has priority over
new claims. It atomically enters target maintenance and confirms idle before any
service replacement.

The stable supervisor stops the complete old group and proves its processes
exited before starting replacements. Deleting a PID file or sending a signal is
not sufficient proof. It starts one selected bundle, checks the agent, runtime
and launcher, and completes the matching maintenance reservation only after the
startup checks pass. Accepted software remains selected and survives reboot.

The supervisor appends its own log and the stdout and stderr of the runtime,
agent and launcher to `/run/fogcast/software/supervisor.log`. The file rotates
once, at 2 MiB, to `supervisor.log.1`. The directory is root-only tmpfs, so a
stalled data disk cannot block the log or drop it. The same bytes are copied to
the supervisor process stderr. `start` puts that process in a new session and
points stdin, stdout and stderr at `/dev/null`, so a closed caller pipe cannot
deliver SIGPIPE. `run` ignores SIGPIPE for the same reason when stderr is a
pipe that closes.

Each service in the group receives `XDG_CONFIG_HOME=/media/fat/fogcast/state`
and `XDG_STATE_HOME=/media/fat/fogcast/state`. The supervisor creates that
directory when `/media/fat/fogcast` is already present. `launcher.json`,
`agent.toml` and `target-id` stay beside it. Tenfoot stores
`FogCast/tenfoot.json` and `FogCast/rooms/<id>.state.json` underneath it.
Home's last tab is `home.tab` in
`FogCast/rooms/example.home.state.json`. A state directory that cannot
be written is logged once; the launcher keeps running.

An accepted launcher that exits is restarted
without stopping the runtime or agent, so a menu crash does not leave a frozen
frame or drop an execution lease. An accepted agent or runtime exit restarts
the whole group automatically, including when an execution lease was active:
those processes are already gone, so the supervisor stops what remains, confirms
each exited process group on its own term and kill deadline, and starts the
runtime, agent and launcher again. The replacement does not replay the boot
admission credential. A durable activation that is still queued is passed into
the new agent's startup admission, so claims stay behind it. Applying,
recovering, or blocked maintenance stays on the reservation the new agent
reloads. The replacement remains in recovery until the agent and runtime are
idle and the launcher has been ready for ten uninterrupted seconds. If that
window does not arrive within three minutes, the supervisor stops the group and
retries with the same backoff. A group that dies quickly backs off from one
second to thirty seconds. If startup itself
fails, the supervisor stays up, records the error in that log, and retries with
backoff instead of exiting. A failure before the status socket is open retries
the whole startup; a failure after it is open keeps the socket serving the error.
An autonomous group restart gives the start call its own three-minute timeout,
followed by a separate three-minute readiness budget. The readiness budget lets
persistent core-library recovery finish before the agent's health endpoint
becomes available.

**Damaged data partition.** When three starts in a row fail because the kernel
cannot read or write `FESDATA3`, the supervisor unmounts it and starts the
image's own factory software. `GET /v1/kit/software` gives the reason in
`storage_error`, and installs and activations are refused. The kit stays in this
state until its next start, which tries the partition again. A failed hash,
signature, identity, owner or mode check is not such a fault and still blocks the
start. The count starts again after any other failure. This is a
deliberate exception to the no-fallbacks rule in `AGENTS.md`, approved by Deano
on 2026-12-25.

**The kit's FogCast host** (#863 slice 5) is a fourth supervised process, kept
apart from the service group above:

- **When it runs.** The supervisor starts `bin/fogcast-kit host` during
  activation, before launcher readiness. Tenfoot reads the host session before
  presenting or reporting readiness.
- **Independent restart.** Its exit restarts it alone, with the launcher's
  one-to-thirty-second backoff, and never stops the agent, runtime or a running
  core. `GET /v1/kit/software`'s `service_fault` reports it while it
  restarts, when the service group has no fault of its own; unlike a group
  fault, it does not refuse uploads or activations.
  A host that cannot start prevents the launcher from becoming ready, so
  activation cannot complete. It receives the group
  environment without `FES_SOFTWARE_REQUEST`, `FES_SOFTWARE_READY_FILE` and
  `FES_SOFTWARE_RECOVERY_FENCE`.
- **Backoff.** A host that keeps exiting within two seconds of starting backs
  off from one to thirty seconds, measured on the life it had. The launcher's
  backoff is measured the same way.
- **Stop.** It stops alongside the launcher, so four processes still fit three
  sequential stop slots. A process left in an exited host's group is killed.
- **Proofs.** The operator acknowledgement and power-cycle proofs check the
  same three services whether a host is running, restarting or absent.

### Root-only named-service restart

The base supervisor also exposes a local operator command for one-service
diagnostics:

```sh
fes-kit-software restart-service fogcast-kit --request-id <64-lowercase-hex>
fes-kit-software restart-service fogcast-tenfoot --request-id <64-lowercase-hex>
fes-kit-software restart-service fogcast-tenfoot --request-id <64-lowercase-hex> \
  --target-id 73dc9f5f-1a12-4a95-a820-a9b4e600769a \
  --package-id 185e40df05c9efb15901bbf521c529a0121403c5b0bbee0ca5c613d6728ff433 \
  --runtime-generation <current-generation>
```

The command requires root and talks to `/run/fogcast/software-restart.sock`, a
mode-0600 Unix socket whose peer UID is checked by the supervisor. It is not
forwarded through the replaceable agent or network API. The only accepted
service names are `fogcast-kit` and `fogcast-tenfoot`; the caller cannot pass a
PID, executable, arguments or environment. The supervisor restarts its own
child from the verified active bundle and serializes the request with software
operations and recovery ticks. It refuses a queued activation, unreleased
operation, blocked appliance gate, maintenance reservation, uncertain execution
fence, missing service, stale child identity or active group recovery. It does
not acquire/release a lease, change selection/generation, or touch runtime and
agent processes.

The default session policy requires native idle and a free execution lease. For
the #1490 continuity diagnostic, a live session is allowed only when the
request supplies the exact Pong target
`73dc9f5f-1a12-4a95-a820-a9b4e600769a`, package
`185e40df05c9efb15901bbf521c529a0121403c5b0bbee0ca5c613d6728ff433`, and current
runtime generation. This is the canonical package content ID for the physically
accepted exact-head Pong artifact. It retains the same `fes.pong` core, DE10-Nano
target, `fes.simple-game` ABI 1.0, and four required interfaces as the retained
package, while its payload and build provenance produce a different content ID.
The prior package ID and all other package IDs remain outside this diagnostic
exception. The supervisor rechecks runtime and lease state through the operation
and readiness window; a change aborts the request and lets the existing recovery
path take ownership.

Success requires the old process group to be empty, a different PID/start-time
identity, unchanged sibling identities, and ten uninterrupted seconds of
functional readiness. An idle Tenfoot restart must publish its frame-ack readiness
marker for the replacement PID and active bundle. During the permitted live Pong
diagnostic, Tenfoot instead publishes a separate paused-session adoption marker:
its host observation and render-loop heartbeat must both be fresh, and the marker
must identify the replacement PID, bundle, target, package and runtime generation.
This marker never grants frame readiness or software activation readiness. It is
invalidated on host failure, session change, resume or shutdown. `fogcast-kit` must answer its local
health API with the expected target reachable. Idle diagnostics also require
target readiness; live diagnostics require an active target and a host session
that has adopted the exact target, package and runtime generation. A failed readiness
attempt is stopped and left to the existing one-to-thirty-second backoff.
Results, including refusals and interrupted requests, are kept on FESDATA3 for
30 days, up to 256 records. Reusing an ID with the same request returns the
stored result; changing the body under that ID is a conflict. If the supervisor
restarts mid-operation, the result becomes `interrupted` and that request is
never replayed.

After the software-state gate passes, a named restart has a 202-second request
deadline: the existing 22-second process-group stop bound plus the normal
180-second functional-readiness budget.

Bundle verification completes before the service startup clock begins, while
the current group is still running. Each start checks that the verified tree
has not changed. Stopping services, starting replacements and first observing
readiness share one three-minute deadline, including startup retries and the
agent's persistent core-library recovery before its HTTP listener opens. Once a
successful readiness observation occurs within that deadline, the same group
must remain ready for ten seconds; a failure after the deadline fails the
attempt. Polling and a bounded final probe have a small additional allowance.
Factory trial startup follows the same rule, subject to the independent image
trial watchdog's 180-second outer deadline. Verification and elapsed readiness
do not require a working real-time clock on the kit.
The runtime must finish native initialization through its own authenticated
protocol socket before the agent or launcher starts. Clean idle permits normal
startup. The exact terminal `reboot_required` state with `idle_failed` in the
`recovery` phase permits diagnostic services to start inside maintenance, but
cannot pass readiness or reopen execution admission. A dependent service failure
therefore cannot terminate normal native initialization midway.

A failed startup permits one automatic attempt to restore the recorded prior
bundle. That attempt is recorded durably before recovery starts. If the image
cannot run that bundle, the attempt starts the image's factory software instead;
once that recovery succeeds, the failed request is completed and the incompatible
selection remains recorded and held back while the factory runs. Normal boot
uses the same held-back behavior without changing the selection. A
reboot cannot reset the attempt budget. Failed recovery or an unkillable old
runtime leaves explicit recovery-required status and keeps execution blocked.
Successful activation changes only the matching software selection; failed
candidate recovery preserves that selection, the host, base image, core library
and unrelated deployments. Bundle updates must preserve
compatible configuration and persistent data formats for prior recovery.

On images with catalog transition support, a changed-bundle activation also
checkpoints the kit host's `state/library.sqlite3` after the complete old group
has stopped. The software operation's ID, generation and prior/candidate bundle
IDs, the bundle actually running before the stop, and persistent-storage identity
bind that checkpoint. The image's authenticated, retained factory
`fogcast-kit catalog` helper validates SQLite and includes committed WAL data
without migrating the catalog. This is local supervisor work under its existing
worker lock and maintenance reservation.

Catalog work has its own time limit, three minutes plus three seconds per MiB of
the largest catalog present, live or checkpointed, because it reads whole files
many times. The three-minute
startup deadline begins after it. A recovery whose live catalog still equals its
checkpoint replaces and retains nothing: it verifies both and starts the prior
bundle.

When selecting a bundle with a recorded earlier catalog, the supervisor restores
that catalog only if the live schema is newer. It first retains the complete live
catalog, including newly imported firmware and media. A failed candidate recovers
the checkpoint of that exact operation; a failed return to an older bundle
therefore recovers the newer catalog it just retained. A missing, corrupt or
foreign required record blocks the transition. A known factory helper's supported schema
prevents a stale trial-boot checkpoint from replacing a readable current catalog.
Recovery also checks that the resolved recovery bundle can read its checkpoint.
Same-format activations preserve current data, and ordinary host, UI and
service-group restarts do not restore checkpoints.

Activation also requires the selected host to serve its own revision through the
health API. Target readiness may remain false while software maintenance is held.
An older host that cannot reopen the catalog cannot be accepted merely because
the runtime, agent and launcher are running.

Only the main catalog is restored. Configuration, library settings, favorites,
history, package files and media-cache remain current. Checkpoints and retained
catalogs live beneath the software control directory's `catalog-transitions/`.
After every catalog transition, successful or not (including a failed `Apply`
or `Recover`), the supervisor keeps the three newest
transitions by journal sequence, the pending operation and unreleased completion,
and the bounded rollback/readability records for the current and previous
selections. A record is associated with a selection by `Source`, the bundle
that ran before that transition: `Apply` looks up the target bundle in `Source`
when it chooses a prior snapshot. `Request.Candidate` names the bundle moved
to, so matching only candidates would miss the snapshot used when rolling back
to the previous selection. Kept records also retain any transition named by
their rollback `Target`. Old receipt-ledger IDs alone do not retain snapshots.

For the current and previous source bundles, pruning keeps the newest usable
record for `Apply` and the schema Pareto records that `recoveryReadable` may
need to prove an unknown legacy recovery bundle can reopen a checkpoint. Other
sources' historical readability evidence is dropped; a known helper reports
its supported schema directly. Other transition directories, including their
`rollback-retain/` and `recovery-retain/` data, are retired only after being
atomically moved outside the journal. A pruning error is logged and does not
fail activation. Existing snapshots on a kit, including CBL, are first
eligible for pruning after the next catalog transition, successful or not,
with this supervisor installed. The retained catalogs are not automatically
merged into a later catalog. Offline helper commands require the host to be
stopped and are not an online backup API.

Every checkpoint is a full copy of the live catalog (about 178 MB on CBL), and
the data partition is small. Before it copies a checkpoint, the supervisor
checks the free space on that partition against the live catalog size plus a
64 MiB margin. If it is short, it applies the retention above and checks again.
If it is still short, the transition fails early with `insufficient space for
catalog checkpoint: need N bytes free, have M after pruning old catalog
transitions`, before the checkpoint, any restore, or any slot change. The small
journal record is written first, so the normal recovery path restores nothing
and keeps the running software. If even that record hits ENOSPC, the
supervisor removes the unpublished operation directory, prunes and retries
once. If it still cannot be written, nothing has touched the catalog, and
recovery in the same process proceeds without a journal for that operation.
A restore (rollback or recovery) applies retention when its copies might not
fit, but is never refused for space, because a refused recovery leaves the
kit blocked. Snapshots needed for rollback are never pruned to make room. A
partition full of rollback evidence therefore refuses a new activation instead
of discarding them.

The transition hook is part of the OS-owned supervisor. A userspace bundle alone
cannot add it to an older image. Install and qualify an image containing the
repaired supervisor before relying on catalog rollback. Before restoring an older
image, restore its compatible bundle and catalog through the repaired supervisor,
following the software-before-image order below.

During an appliance trial boot, the supervisor uses the factory software group
and preserves the data gate. The trial host stays on temporary storage across
independent restarts, including after confirmation mounts persistent storage.
After confirmation the supervisor reconciles persistent storage
and queued intent. A selection the confirmed image cannot run stays held back
while the factory software keeps running. A pending OS image change defers
software activation. Software installation joins appliance-operation draining;
the stable supervisor also serializes installation and activation and checks
the appliance gate itself. Queue and cancellation remain available while
execution is deferred.

### Acknowledge a failed recovery

A failed automatic recovery stays fenced. Rebooting or restarting the supervisor
does not replenish its attempt budget. If the compatible prior group or the
image's factory group is already running, an operator can explicitly acknowledge
that group without restarting it. Inspect the failed operation, selection
generation, recorded selection, active bundle, base identity and boot ID first.
On the kit, as root, use a fresh action
identifier and those exact observed values. An action identifier names one
operator act: each repair below refuses one that another repair already
recorded.

```sh
fes-kit-software acknowledge \
  --operation FAILED_OPERATION_ID --generation OBSERVED_GENERATION \
  --selected RECORDED_SELECTED_BUNDLE_ID \
  --base RUNNING_BASE_IMAGE_SHA256 --boot CURRENT_BOOT_ID \
  --action FRESH_64_CHARACTER_LOWERCASE_HEX_ID
```

This command verifies the compatible running bundle, supervisor and its complete
service group. When the recorded selection is incompatible with this image, the
factory bundle must be active and healthy; successful acknowledgment completes
the failed operation while preserving the held-back selection and generation.
Its result distinguishes the durable selection from the running bundle. It
checks that the failed operation still holds this boot's maintenance reservation
and that the stored grant authenticates against the agent's persisted copy. It
then requires ten seconds of native idle and launcher readiness before it
changes anything. Only then does it record the
acknowledgment and end that reservation with the operation's stored grant; it
never resumes the reservation. A separate durable acknowledgment retains the
original failure and operator action identity. Selection and generation stay
unchanged; if the factory was running in place of an incompatible selection, it
remains the runtime fallback and the held-back bundle stays recorded. The
command neither starts a service nor retries the candidate. Missing services,
changed identities, another operation or failed readiness leave the
journal and the reservation as they were, so execution stays blocked and
`prepare-power-cycle` still applies. Inspect status after an uncertain reply;
repeat only the same action and exact identities to reconcile it.

If the previous service group is absent or unhealthy, this command cannot repair
it. Do not edit selection state or reset the automatic recovery phase. Prepare a
power cycle as below when the runtime reports `reboot_required`. Otherwise a
hard power-supply cycle leaves the kit in [recovery
exhausted](#leave-recovery-exhausted), which the factory selection there repairs.

### Prepare a required physical power cycle

If the exact running native runtime reports `reboot_required`, prepare the failed
operation **before** the documented hard power-supply cycle:

```sh
fes-kit-software prepare-power-cycle \
  --operation FAILED_OPERATION_ID --generation OBSERVED_GENERATION \
  --selected RECORDED_SELECTED_BUNDLE_ID \
  --base RUNNING_BASE_IMAGE_SHA256 --boot CURRENT_BOOT_ID \
  --action FRESH_64_CHARACTER_LOWERCASE_HEX_ID
```

This root-only action verifies the native runtime and existing reservation
without retrying cleanup. It also accepts a healthy supervised group running
the image's compatible factory when the recorded selection is incompatible. The
reservation must still be blocked; one in any
other state is reported as that state, not as a grant that does not match. It
preserves the original failure in a durable audit, cancels that failed software
request, and leaves the current boot fenced in its existing maintenance
reservation. It does not release maintenance, restart a service, change the
committed selection or initiate a reboot. Its result is
`prepared-awaiting-physical-cycle`, not successful recovery.

The operator must then perform the [documented hard power-supply
cycle](../sources/FogCast/docs/DEVELOPMENT.md#updating-target-software).
After boot, verify the actual base, committed/active bundle, generation, native
idle readiness and free admission. A changed boot ID alone does not prove power
removal. Preserve any newer queued operation; preparation and delayed retries
cannot cancel it or restore an older selection. If another update activates,
report its new generation instead of treating the earlier selection as current.

### Leave recovery exhausted

A boot that finds the failed operation still blocked starts nothing. The
supervisor reports `software recovery exhausted; operator intervention
required` and keeps retrying, but the kit has no launcher, video, agent or
local control. An unprepared hard power-supply cycle after a failed recovery
leaves a kit here. Read the identities from `fes-kit-software status` and
`/proc/sys/kernel/random/boot_id`, then on the kit, as root:

```sh
fes-kit-software select-factory \
  --operation FAILED_OPERATION_ID --generation OBSERVED_GENERATION \
  --selected COMMITTED_SELECTED_BUNDLE_ID \
  --base RUNNING_BASE_IMAGE_SHA256 --boot CURRENT_BOOT_ID \
  --action FRESH_64_CHARACTER_LOWERCASE_HEX_ID
```

This root-only journal action selects the running image's own factory software,
the one release that image is built to run. It verifies that software as the
supervisor starts it, and requires the retained copy that lets a later image
resolve the selection. It refuses while any supervised process runs, or while
this boot still holds a maintenance reservation; perform the [documented hard
power-supply cycle](../sources/FogCast/docs/DEVELOPMENT.md#updating-target-software)
first. It preserves the original failure in a durable audit and cancels the
failed request. It commits the factory software as the selection with the next
generation, and the earlier selection becomes the previous bundle; when the
factory software is already selected, only the failed request ends. It never
starts, stops or signals a service, calls the agent, mints a credential or
changes the image. Its result is `factory-selected`.

This explicit selection after recovery is exhausted is separate from automatic
factory fallback. During boot or the single prior-bundle recovery attempt, a
compatible factory runs in place of an incompatible selection while durable
`Selected`, `Previous` and `Generation` stay unchanged; the selection remains
held back and is reported as `held_back`.

The waiting supervisor retries startup at most 30 seconds apart. Its next
attempt starts the factory software with a fresh boot admission and the usual
readiness checks. Verify that status reports the factory software as active and
selected, nothing pending and no storage error. Inspect status after a failed or
uncertain reply. While the operation is still blocked, repeat the same action
and identities, or use a fresh action identifier, which also works after a
reboot; only one action ends the operation. From there use the ordinary paths:
activating another bundle keeps its one automatic recovery, which now returns to
the factory software. To return to an earlier image, roll back through the
[appliance update path](appliance-releases.md#update-and-recover), then activate
a bundle that image runs.

## API and evidence

All network routes use the target agent's existing bearer authentication and
proxy to the fixed root-only supervisor socket at `/run/fogcast/software.sock`.
They do not require an execution lease:

| Route | Effect |
| --- | --- |
| `GET /v1/kit/software` | Active, selected, pending and completed operation state, and a held-back selection with its reason |
| `GET /v1/kit/software/releases` | Installed immutable bundle inventory |
| `POST /v1/kit/software/releases` | Install a bounded `application/octet-stream` tar |
| `POST /v1/kit/software/activate` | Queue `{id,candidate,requester,expected_generation}` |
| `POST /v1/kit/software/cancel` | Cancel `{id,expected_generation}` while queued |

Authenticated health has a separate `software` object with only `active_bundle`,
`base_identity`, `selected` and `generation`. Health is polled, so the operation
queue and receipts stay on `GET /v1/kit/software`. If the supervisor cannot
answer, health reports the bundle and base identity the agent was launched with.
Existing sealed image `artifacts` retain their base-image provenance. Public
health omits `software`.

The supervisor owns the entire group lifecycle. Managed diagnostics use a private host and an explicitly installed software
bundle. File-swap, baseline and restore commands refuse managed images before
staging files, taking maintenance or stopping services. Returning to an earlier
installed bundle is another explicit activation with the current generation;
there is no automatic stock restoration after a successful update. On a shared
kit, when the task installs a bundle, install the PR bundle on the running
image. Software goes before the image: before an image update, activate a
bundle the new image accepts. After use, if the booted image is not the
baseline named in the Powerboat status file, explicitly activate the
designated baseline bundle against the current generation first when the
running image accepts it, then restore the baseline image through the
appliance update or rollback path and verify the boot. When the running image
refuses the baseline bundle, restore and verify the image first, then
activate the baseline bundle, as [kit sharing](kit-sharing.md) requires.
Activating a bundle does not change the booted image and leaves the
successful selection installed. Verify the active bundle before logging the
kit restored. A core-only run that does not
change the bundle does not install one. Do not cancel another owner's pending activation to
clean up. Kits take no file or configuration overlays.
[Kit sharing](kit-sharing.md) describes execution ownership;
[appliance releases](appliance-releases.md) cover OS changes and boot identity.
Software tests establish host behavior. They do not establish card power-loss
behavior, physical startup, HDMI/input/media behavior or exact-artifact kit
acceptance for a new bundle.

## Build an update without rebuilding the OS

On Linux amd64, retain the verified `linux.img` and its reviewed SHA-256 from the
appliance release manifest. Keep the matching verified SDK cache from that image
build, or set `FES_TARGET_IMAGE_SHARED_CACHE` to its absolute cache path. An empty
DE10 cache is filled with `make kit-sdk`, which publishes the current image key's SDK
at `$FES_TARGET_IMAGE_SHARED_CACHE/toolchains/<key>/` (or the checkout toolchain
cache when the variable is unset). That command uses the pinned Buildroot
sources, target-image builder, `fogcast_toolchain.fragment` and key that
`build-target-image.sh --ensure-toolchain native-dev` uses. It fetches the
Buildroot checkout and the pinned Linux kernel into the checkout's target-image
source cache. It does not fetch the image-creator tree, and it does not need core
packages, idle or splash RBFs, or the native runtime input lock.
Commit the new software sources, then run:

```sh
make kit-software \
  KIT_SOFTWARE_BASE=/absolute/path/linux.img \
  KIT_SOFTWARE_BASE_SHA256=REVIEWED_IMAGE_SHA256 \
  KIT_SOFTWARE_VERSION=kit-2026.10.16
```

The command freezes the committed FES HEAD, builds the agent and both launchers
with the selected Go version, and builds the runtime with the pinned container
and verified cached ARM SDK. In the same container it builds the fes-window
module against the pinned kernel commit. It reads that commit from the bare
repository `linux-kernel.git` in `FES_TARGET_IMAGE_SHARED_CACHE` when present,
and otherwise from the checkout's target-image source cache, which
`image/scripts/fetch-target-image-sources.sh` fills. This lets a cold shared
cache use the worktree copy fetched by `make kit-sdk`. In either cache,
`refs/target-image/pinned` must name the locked commit, as the fetch script leaves it.
A base image carries no kernel: every card boots the kernel in
`boot-media.lock.toml`, and appliance releases must keep it. The build refuses a
kernel source pin that the source lock does not pair with that boot kernel. It
copies application assets from that same source snapshot. It never runs an OS
image build or an FPGA package producer. A missing or mismatching SDK fails
explicitly and tells you to run `make kit-sdk`. A missing kernel source fails
explicitly; `image/scripts/fetch-target-image-sources.sh` fills the bare
repository the module build reads.

A DE10 kit software bundle also builds and ships the static
`pc386-native-capture-reader` beside `mister-runtime`. It is used only by the
opt-in, session-bound recording path when the active PC386 package declares
`fes.capture.pc386-native` 1.0. The companion ships in DE10 kit updates.

The image hash is required: an extracted filesystem or a self-authored base
receipt is not a substitute for the reviewed image identity. The command hashes
a private image copy before extracting the factory and system-library trees,
then validates factory integrity and the new software's architecture, dynamic
library dependencies and versioned symbols against the retained base contract.
It also refuses a runtime that does not accept every interface the base
image's menu requires, and lists the runtime's menu interfaces in the bundle
manifest.
The supplied image stays unchanged.

For a DE25 software update, select the board and retain the output directory of
the matching verified image build. Import its compiler first, then build the
software against the reviewed managed factory base:

```sh
make kit-sdk \
  BOARD=de25-nano \
  DE25_IMAGE=/absolute/path/verified-de25-image

make kit-software \
  BOARD=de25-nano \
  DE25_IMAGE=/absolute/path/verified-de25-image \
  KIT_SOFTWARE_BASE=/absolute/path/managed-de25-rootfs.img \
  KIT_SOFTWARE_BASE_SHA256=REVIEWED_IMAGE_SHA256 \
  KIT_SOFTWARE_VERSION=de25-dev.1
```

The base must already be a managed DE25 image with authenticated factory
software, its base contract and MENU requirements. Both the headless bring-up
image and the managed-base intermediate can supply an SDK; neither has the
factory metadata needed to accept an update bundle. A verified managed-factory
output may also supply the SDK. SDK choice does not establish kernel, MENU,
hardware or update acceptance. Both targets retain the same reviewed-base hash, ELF/library,
interface and immutable-publication checks.

DE25 authenticates the selected image and original Git producer on every SDK
request, then caches the exact original archive under
`$FES_TARGET_IMAGE_SHARED_CACHE/toolchains/<key>/`. Without that override it
uses the standard shared cache's `target-image/toolchains/<key>/`. The key
binds archive SHA-256, board and architecture; identical bytes can share the
cache while receipts retain the actual selected producer, profile, kernel and
rootfs identities. A cache hit cannot replace missing or invalid source-image
authority. Missing/corrupt cached bytes are imported again from that verified
source. Cache `host.tar` and its hash receipt retain the original compressed
archive bytes; the existing builder checks a private copy, extracts its original
root and relocates that private SDK. No shared relocated toolchain is executed.

`KIT_SOFTWARE_BOARD` defaults to `BOARD`, and `KIT_SOFTWARE_DE25_IMAGE` and
`KIT_SDK_DE25_IMAGE` default to `DE25_IMAGE`; explicit overrides remain available.
DE10 stays the default. Supplying a DE25 image without independently selecting
DE25 is refused. The [SDK workflow record](validation/2026-11-02-de25-sdk-workflow/README.md)
contains actual Make import/cache-hit, normal runtime and Cortex-A76 QEMU
evidence. Complete factory/update publication and native kit acceptance remain
open.

Static-expansion qualification software is an explicit opt-in:
add `KIT_SOFTWARE_DE25_STATIC_EXPANSION=1` to the DE25 command above
(direct CLI: `--de25-static-expansion 1`). The default is `0`; other values
and enabling it for DE10 are refused. The producer ignores an ambient
`ENABLE_DE25_STATIC`, passes the selected value explicitly to the runtime
build, and records it in `receipt.json` as `runtime_make_variables` and in
the toolchain record. Ordinary factory/source builds still select `0`.
An enabled software build does not qualify a persona or install a kernel.
The runtime also requires the matching `de25-cold-persona-retained-v1` kernel
contract, qualified packages and separate physical acceptance. Selection is
static: Stop, then launch a fresh full base with the chosen persona.

The older Linux static-expansion path still keeps partial-persona hardware
loading unsupported: it can leave Linux unresponsive (archive DeanoC/fes#1568).
That deferral does not describe the HDMI+PR shell, which loads personas on
`de25-hdmi-pr-shell-v1`. Use the default-off software and an ordinary ZX81
catalog for development of the Linux expansion path.
Deano waived expansion acceptance as a blocker for the ordinary development-kit
milestone; the [scoped waiver and physical control](validation/2026-11-08-de25-ordinary-dev-kit/README.md)
do not qualify partial loading or diagnostic firmware.

The default output is the new directory `out/kit-software/<version>/`, containing
`bundle.tar` and `receipt.json`. Override the directory with
`KIT_SOFTWARE_OUTPUT=/absolute/new-release-directory`. Existing output directories
are never overwritten, including when two builders compete. Failed builds leave
prior outputs intact. The receipt closes the bundle digest, file inventory,
selected source and tree identities, base image/factory/ABI identities, Go
version, SDK/container identities, and the fes-window module with the kernel
commit, release and boot kernel digest it was built for. It explicitly records
`deployed: false`.

Install `bundle.tar` through the software-release client and request activation
separately. Build receipts do not establish hardware acceptance. If the retained
base cannot satisfy the new software's ABI, change its dependencies or plan an
explicit base-image upgrade; that image runs its factory software until you
activate a bundle built for it. Host software and installed core packages
remain independently managed.

For producers that already have a closed payload, the lower-level
`image/scripts/kit-software.py --base-root ... --payload ... --output ...
--version ... --fogcast ... --runtime-revision ...` command remains available.
Its caller is responsible for authenticating the extracted base against the
reviewed original image; prefer the parent command for ordinary updates.
