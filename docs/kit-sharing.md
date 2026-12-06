# Sharing a development kit

## Shared kits and Powerboat (READ FIRST)

Outside agent sessions have ignored these rules. Obey them.

1. MUST claim the kit before you touch it, and log the result when you
   finish. There is no separate Powerboat host claim. Record owner, PR,
   and start time in that kit's Powerboat status file:
   `~/kit-status/kitA-STATUS.md`, `kitB-STATUS.md`, or
   `de25-TRWU8J8G-STATUS.md` for Kit D25. That
   log is the single source of truth. NEVER take a kit that is leased or
   claimed by someone else. NEVER use a Slack reservation, and NEVER
   require a person to be present.
2. Kits A and B are both designated test kits. They are interchangeable.
   DE25 changes use Kit D25 (`de25-j8g`, serial `TRWU8J8G`); never route
   them to A/B or route DE10 work to D25.
3. When a task installs a bundle, install that PR bundle on the kit's
   running image. A core-only run that does not change the bundle does not
   install one. Software goes before the image: before an image change,
   activate a bundle the new image accepts (`fes-update` refuses an image
   whose menu interfaces the selected bundle lacks). After use, restore the
   designated baseline image and bundle the status file names, and log that
   restore. Activating the baseline bundle does not change the booted image.
   If the booted image is not the named baseline, first activate the
   baseline bundle if the running image accepts it, then restore that image
   and verify the boot; otherwise restore and verify the image, then
   activate the baseline bundle. Verify the active bundle before logging the
   kit restored. Confirm the kit is idle and lease-free before you release
   it.
4. MUST keep Kit B's `u-boot.txt` line `usb-storage.quirks=152d:0583:i`.
5. Destructive actions need Deano's explicit OK: reimage, an image or
   boot-config change, killing other people's processes, and closing PRs.
6. These stay pre-approved: deleting old images (keep the running image
   and the previous one), SD reburn, and bundle install-then-restore.
   Never delete a factory or known-good rollback image. Before an SD
   reburn, verify the device path is that kit's SD card.
7. NEVER use broad `pkill` or `killall` patterns on Powerboat (for example
   `pkill -f run.sh`). Kill only PIDs you started. Give your scripts
   distinctive names.
8. NEVER run interactive OAuth or browser logins on Powerboat. Its harness
   `BROWSER` setting makes `xdg-open` loop and fork-bomb the host.

Firmware, ROMs, media and software may be placed on either kit. Use the
applicable kit lease and supported install, activation or media-delivery path;
these rules do not require keeping those artifacts on a host or Powerboat.

GPU jobs follow the [Shared GPUs](../AGENTS.md#shared-gpus) section.

## Development host protocol

Keep the operator-selected shared host and its autostart setting unchanged.
Coding, builds, simulations and package preparation do not require stopping it.
For automated diagnostics use a private host with its own binary, configuration,
port, catalog and evidence directory through the [package acceptance
lane](package-acceptance.md). Do not replace the shared host or mount its live
library to test a branch. Stop only the private host you started.

Several idle hosts may inspect the same kit. The target lease admits one
execution owner; a competing launch must report busy without stopping another
session. Do not run two controllers for the same owned session. Keep the normal
menu available between probes and during long builds. Launcher changes on a
managed image use a bundle update; do not disable the shared host as routine
cleanup.

Claim the kit in its Powerboat status file before use and log the result
there when you finish. There is no separate Powerboat host claim. That
file is the single source of truth. GPU jobs follow the
[Shared GPUs](../AGENTS.md#shared-gpus) section. Do not open a Slack
reservation, and do not require a person to be present. The target lease
remains the execution lock for ordinary use:
loading a core, supplying media/input, collecting diagnostics and stopping
the session. It does not replace the status-file claim.

Reimage, an image or boot-config change, killing other people's processes,
and closing PRs need Deano's explicit OK. Deleting old images (keep the
running image and the previous one), an SD reburn, and bundle
install-then-restore are already approved. Never delete a factory or
known-good rollback image. Before an SD reburn, verify the device path is
that kit's SD card. Coordinate disruptive maintenance such as replacing or
restarting shared services. Coordinate the managing
service, not just its PID: restart policies can undo a process kill. Slack
is not a push notification channel for this harness; poll a thread when a
reply is needed. Coordination does not replace the status-file claim or the
lease, and it does not authorize another device.

Managed kit software is installed as an [immutable bundle](kit-software-releases.md)
and activated at the next released idle boundary. Install the PR bundle on the
kit's running image; a userspace bundle does not replace that image. Use
private hosts for branch diagnostics. Managed images reject temporary
binary/configuration swaps. After use, restore the designated baseline the
status file names and log that restore. Bundle restore is an explicit
activation of the baseline bundle against the current generation. That
activation does not change the booted image. The normal path installs the
PR bundle on the running image and leaves that image in place. Software goes
before the image: before an image change, activate a bundle the new image
accepts ([image compatibility](kit-software-releases.md#image-compatibility)).
If the booted image is not the named baseline, first activate the baseline
bundle if the running image accepts it, then restore the image through the
[appliance update or rollback](appliance-releases.md) path and verify the
booted image. Otherwise restore and verify the image, then activate the
baseline bundle. Verify the active selection before logging the kit
restored. Do not log a bundle activation as an image restore. Bundle
install-then-restore is pre-approved. [Kit software releases](kit-software-releases.md)
keep a successful selection installed and do not restore a stock bundle
automatically. This post-use bundle step is that explicit activation. It
is not a file-swap restore, and it does not cancel another owner's pending
activation. The stable supervisor owns the complete service group.

DE25 follows the same claim, lock, exact-head HIL, restore and recovery rules
as A/B, with its serial-bound ledger and independent restore baseline in
[the DE25 kit HIL guide](de25-kit-hil.md). Claim both
`~/kit-status/de25-TRWU8J8G-STATUS.lock` and
`~/kit-status/de25-TRWU8J8G-STATUS.md.lock`, append the standard `KIT D25 IN USE`
record, and hold the locks through restore verification. Capture only through
`/dev/v4l/by-id/fes-ms2109-hil`; the raw MS2109 device is prohibited. Release
the kit only after runtime idle, lease-free state, image and bundle identity,
and the recorded restore diff all pass. On restore failure, use only J8G's
serial-by-id console and the documented serial-checked reboot/reimage path;
never touch TRWU8CBL or ttyUSB0/ttyUSB1. Keep the D25 promotion timer enabled
only after the first MENU+ZX81 baseline promotion passes cleanly.

Host, agent and runtime revisions may differ when their advertised contracts are
supported. Diagnostics pin the active bundle and base-image digests; sealed
base-image runtime provenance does not identify the active bundle. Record each
exact artifact independently. A new core using a supported
ABI uses package import/selection/launch rather than a kit-file swap or OS update.
An appliance update is the designated baseline only when the status file names
it. After use, restore the baseline image and bundle that file names.

## Claim a development session

From `sources/misteross`, using your private FogCast configuration:

```sh
python3 scripts/kit.py --config /absolute/path/config.toml status
python3 scripts/kit.py --config /absolute/path/config.toml session \
  --owner agent-name --purpose 'OSS bring-up'
```

The session accepts these commands on stdin:

```text
load /absolute/path/to/core.rbf
stop
status
load /absolute/path/to/next-core.rbf
release
```

`stop` returns hardware to idle and retains ownership. `release`, EOF, or normal
process exit attempts cleanup and release. Repeat uploads in the same session;
compiling does not claim the kit. The CLI streams files through the existing
FogCast development-RBF endpoint; it does not change artifact/build recipes.

The normal FogCast host shares one lease between launches and remote input.
Explicit user Stop (empty-body `POST /api/v1/session/stop`) releases it after
cleanup. Sofa Soft-stop (tenfoot now-playing B, with `retain_lease: true`)
keeps the grant after that cleanup. Stop used when replacing a game retains
it. A client without ownership cannot claim merely to Stop another
session. Losing renewal disables that client's mutations rather than taking
the kit back automatically. Keep the host running and inspect current ownership
with `GET /v1/kit/lease`; host health (`GET /api/v1/health`) reconciles the
selected target identity and discards stale local authority without stopping
or releasing the replacement owner's session.

While another session holds the kit, leave it running. Lease-denied/busy
responses are not a reason to restart services, restore software or take over.
Once the kit is free, reconcile health/session status and issue one new explicit
Launch. The same host process can claim a new lease and create a new flight and
input stream; it does not replay the expired launch. A host restart is not a
normal lease-recovery step. Supported API/ABI contracts, rather than matching
host/kit source commits, determine software compatibility.

Keep the old session/flight/generation binding on delayed Stop requests. They
must not be rebound to a newer play. If a mutation's outcome is unknown, inspect
current session and ownership before deciding the next action; do not blindly
retry the mutation or infer ownership from the package ID alone.

## Expiry and operator override

A lease lasts **90 seconds** and clients renew every **20 seconds**. If an agent
crashes, disappears or stops renewing, the target revokes the lease. Its input
streams close, admitted operations finish, and input/hardware cleanup runs
before another owner can claim. The target uses monotonic time; relative expiry
in responses handles kits without a working real-time clock.

For an agent that remains alive and keeps renewing, or after fixing failed
cleanup, inspect status and explicitly take over using its current generation:

```sh
python3 scripts/kit.py --config /absolute/path/config.toml status
python3 scripts/kit.py --config /absolute/path/config.toml takeover \
  --owner operator-name --purpose 'recover kit for development' \
  --expected-generation GENERATION_FROM_STATUS \
  --reason 'previous agent is no longer responding'
```

Takeover uses the existing configured bearer credential and enters the same
interactive session. It never interrupts FPGA programming midway. A changed
generation rejects a stale takeover request; inspect again instead of blindly
forcing it. Delayed Stop, release and input requests from the previous owner
cannot affect the replacement lease.

Cleanup failure leaves status `blocked` with a recovery reason. Repair the
underlying problem, then use explicit takeover to retry cleanup. Reboot remains
an operator maintenance option for either designated test kit. Kits A and B
are interchangeable. Agent restart
invalidates old credentials and reconciles/cleans hardware before accepting a
new claim. An abandoned takeover request does not reserve a successfully
cleaned, free kit forever.

## API and boundaries

All routes use the existing bearer authentication:

| Operation | Target route |
| --- | --- |
| Public ownership status | `GET /v1/kit/lease` |
| Claim with owner, purpose and secret request ID | `POST /v1/kit/claim` |
| Renew / release current credential | `POST /v1/kit/renew`, `POST /v1/kit/release` |
| Explicit generation/reason takeover | `POST /v1/kit/takeover` |
| Maintenance status | `GET /v1/kit/maintenance` |
| Promote an owned grant into maintenance | `POST /v1/kit/maintenance/start` |
| Resume/end the exact reservation | `POST /v1/kit/maintenance/resume`, `POST /v1/kit/maintenance/end` |

Mutation requests carry `X-FogCast-Kit-Lease`. Status reports owner, purpose,
generation, remaining milliseconds and reason; credentials are not included.
Claim/takeover retries use the same random request ID to reconcile a lost
response. Cleanup may still be running when release returns `revoking`. Maintenance
reservations have separate operation/generation identities and survive agent
restarts on the same boot. Ordinary claim, takeover and mutation are refused
until matching maintenance completion has confirmed idle. Failed maintenance
stays reserved for explicit repair; it does not expire into another owner's play.

Lease admission covers game launches, development uploads/reboots, Stop, input
attach/detach/streams, session display open/close, cast start/stop, and mesh content pull and link. Mesh
content pull acquires the session grant: a fresh session's first pull claims a
free kit, and a kit held by another session fails closed. Mesh content link
requires that grant. A grant claimed for that ensure is released when Ensure
does not start execution. A grant the session already held, including after
Soft-stop, stays held. Node, slot, and source reads stay available to other
clients, as do status and content-cache operations. A batch slot read is
`GET /v1/mesh/content/slots`. Revocation interrupts stalled HTTP uploads
and input streams, while the existing coordinator retains already-dispatched
physical operations until completion.

Direct SSH/Main FIFO programming, JTAG and unrestricted runtime-socket access
bypass agent enforcement. `make program` is explicitly a maintenance bypass.
Use `kit.py` for ordinary native bring-up and coordinate direct maintenance
with the current owner. A workstation file lock cannot enforce sharing across
hosts; no second lock service or misteross ownership database is introduced.

## Guards a session's own harness must use

A session's kit run is driven by a shell wrapper plus a Python driver, and each
session copies its predecessor's pair. Three habits in those copies cost more
than a retry on 14 November 2026 — two of them left Kit B's lease `blocked`
with "operator recovery required" — so the guards against them live in
`sources/misteross/scripts/kit_hil.py`, beside `kit.py`, and are checked in
`sources/misteross/tests/test_kit_hil.py` (issue #1849).

- **End of run.** `kit_hil.drain(source, execute, mode=...)` runs a command
  file and returns `(done, reasons)`. `mode='batch'`, for a command file that
  is complete when the run starts, ends the run when the file is exhausted: a
  missing final `{"op": "quit"}` then costs nothing. `mode='live'`, for a
  console whose commands are appended while the run watches frames, waits for
  the next one — bounded (five minutes by default, not thirty), and saying
  every heartbeat which command it waits for, that the file has no `quit`, that
  the driver is alive and holds the kit, and when it will end the run by
  itself. A driver that uses neither must not idle silently: a silent wait is
  what read as a dead wrapper.
- **The post-run tail.** `kit_hil.py guard-idle --config PRIVATE.toml` reads
  whether the kit is safe to touch, and the wrapper halts if it refuses
  (exit 3). It is a **read-only observation**: it reports the state at the
  moment it looked, and it claims nothing, so it cannot keep another session
  from claiming the kit and loading a core afterwards. Anything that removes
  files must hold the lease instead — see `clean` below.
  Pass `--target dev` or `--target kit2` to name the kit rather than writing a
  private copy of the host TOML with `selected_target` rewritten; the gate
  prints which target answered and names it in every refusal. Exactly one
  source says which kit it asks about — `--config` (with an optional
  `--target`) or `--url`, or neither and then `FOGCAST_BASE_URL` — and any
  combination is rejected rather than one being picked silently, because a
  guard reporting success about a different kit is worse than no guard.
  It fails closed: an unreachable agent, an agent that is not idle, a lease
  that is not free and a loaded core each refuse, naming what is loaded and who
  holds the lease. It waits out a `revoking` lease for 30 seconds, so a clean
  close does not trip it. A removal under a loaded core preceded the stop/close
  that returned HTTP 500 and blocked the lease; the #1368 record calls that the
  likely cause without showing it, and the gate costs nothing either way.
- **The removal itself.** `kit_hil.clean` removes exactly the trees the run
  created, **inside the lease the run already holds**. It claims, renews and
  releases nothing: the caller passes its own `kit.Session` and client, and
  `clean` verifies that lease from both sides — the session's token, renewal
  and deadline, and the agent's own view that the lease is held with that
  session's generation — then refuses unless the kit is idle with nothing
  loaded. It is a library call for the driver, before it closes its session,
  not a CLI command: only a live renewing process holds a kit lease, so a
  shell tail that runs after the driver has exited has no lease to clean
  under. It reads the run's own `kit-new-tops.txt`/`kit-new-paths.txt` lists
  (the caller passes them), and refuses a path the run did not create, a path
  outside FogCast's three data directories, a data root itself, a path that
  could not survive shell quoting, anything named by `keep` (a shared disk
  image), an empty list, a tree already gone, any path that appears during the
  removal, and a diff larger than the listed trees. A root whose existence
  probe fails refuses too, where a root confirmed absent is simply empty.
  `apply` must be set, or it reports the plan and removes nothing.
  `require_lease` runs again before each `rm -r` and before the verification
  listing, because a renewal can still fail mid-removal and `kit.Session`
  only sets a flag.

  A cleanup used to claim a lease of its own. Five review rounds on PR #1850
  all asked one question — is the lease held for the whole interval, and does
  the exit code say so — and two of their findings were introduced by earlier
  fixes in the same series, so the claim/release cycle was removed rather than
  guarded further. The invariant now: **the run owns its lease for its whole
  life and the cleanup happens inside that, so there is no second interval for
  a lease to lapse across.** The kit still does not enforce any of this — the
  removal is `rm -r` over ssh the agent never sees, and holding the lease
  stops another session claiming the kit, not the removal itself. Issue #1865
  tracks the agent-side operation that would make the kit enforce it.

- **The run's verdict.** Run `kit_hil.py verdict runs/RUN/result.json` and
  carry its exit code into the wrapper's own. A command the kit refused — an
  HTTP 422 `INVALID_ARCHIVE` at admission, say — is recorded in `result.json`
  while the driver's exit code stays 0. The invariant is that no run reports
  success with an error in its `result.json`, and `drain` stops the script at
  the first refused command so nothing runs over a core that never loaded —
  in live mode as well, so a mistyped op on a console ends that run. It stops
  on what an op raises as well as what it returns, and on a `stop` that
  answers `recovery: reboot_required`, which reports no error at all.
- **Liveness.** `kit_hil.run_lock(runs/RUN/kit-hil-run.lock)` is held by the
  driver for the whole run and records its pid and command line;
  `kit_hil.py alive runs/RUN/kit-hil-run.lock` answers whether that driver is
  still alive, through a non-blocking `flock` and `/proc/<pid>/cmdline`. Never
  ask with `pgrep -f`: it matches the asking shell's own command line, which
  is how a live wrapper was read as dead. `kit_hil.program_pids` is the
  `pgrep -x` form for the cases a lock cannot cover.

The drivers on Powerboat are per-session copies that import `kit.py` by path,
so these guards reach a run only once its driver and wrapper call them. The
split is: the **driver** calls `drain`, takes `run_lock`, and calls `clean`
inside its own held session before closing it; the **wrapper's tail** keeps
only what needs no lease:

```sh
python3 "$KH" verdict "$OUT/result.json" || rc=99
```

in place of the `grep '"error"'` each wrapper wrote for itself, and
`guard-idle` where a tail wants a read-only look at the kit first. The
`find`/`comm`/`ssh rm -rf` block in the tail goes away because the removal
moves into the driver, where the lease is. Adoption per session is tracked in
issue #1852.

## Validation

The [same-process recovery diagnostic](validation/2026-10-17-same-process-host-recovery.md)
records the current explicit-relaunch workflow on its named host binaries and
installed bundle. Earlier lease diagnostics below apply to their recorded
artifacts; they do not identify the currently selected kit software.

The state-machine, HTTP, input, agent, host and public session tests include
concurrent claims, expiry with an admitted operation, stale cleanup/takeover,
failed cleanup, retained input neutralization, stalled uploads, real TCP input
stream closure, shutdown ordering, and unsynchronised target clocks. The Python
client tests exercise actual local HTTP transfers, renewal loss and takeover.

On the designated kit, two development loads retained one owner across Stop.
Competing claims, unowned/foreign Stop, input and upload requests were rejected.
Operator takeover cleaned an active development core; delayed old-owner Stop
and release were rejected. An abandoned Pong lease expired after 90 seconds,
returned hardware to idle and allowed a new claim without rebooting. The host
then passed automatic renewal and Pong/Stop/SNES/Stop/Pong/Stop, releasing each
lease. The normal host service also passed Pong launch/Stop after installation.
A real CLI session loaded a development RBF, stopped it and released ownership.

Exact diagnostic binaries, source archives, test logs and hardware results are
retained in `out/kit-lease-diagnostic/`. Hardware classification is diagnostic;
it does not select or publish parent component revisions.

Those earlier diagnostics used target image SHA-256
`80f6d37dfcae4c05dc615367200352defe1df3900e1e4b20e8415e0df38a316d`.
Their final host binary SHA-256 is
`7004094ae2bb74a7f4c70259b684f78fcd5f42203140d391dd71b114e4e6ae39`.
The initial and reviewed host binaries in the evidence directory were superseded
by `fogcast-api-final`; `host-final.json` identifies the tested source snapshot.
The previous installed executable is preserved as
`out/kit-lease-diagnostic/previous-installed-fogcast-api`.

## Baseline promoter source and adoption

The Powerboat timers run `~/lander-hilq/baseline-auto.py`. Its tracked source is
[`scripts/hil/baseline-auto.py`](../scripts/hil/baseline-auto.py); the service
continues to import the existing `baseline` and `hil_paths` modules from
`~/lander-hilq`. Merging the source does not install it or restart the service.
The poller uses the published `current.json` host commit as the comparison
boundary. Failed and interrupted heads remain latched, while a later head is
compared against the complete unpromoted range even when an older cursor was
advanced by a failed run.

After the source has merged and its exact bytes have been reviewed, an operator
can adopt it using `scripts/hil/install-baseline-auto.py`. First check that the
tracked worktree file equals the reviewed merged Git blob; check the current
installed script and compare it with the version reviewed for replacement. At
this change's preparation the installed script's SHA-256 was
`383aa8df7207d6cc5df0ea6db4cefa7a4df54541b7dc989605f28e25b8a0df4b`.
If it differs, inspect and reconcile the intervening change before proceeding;
do not assume the installer should overwrite it.

Use a coordinated exclusive operator window: prohibit new manual starts of the
promoter, including direct Python invocations, until the cutover finishes.
Check for already-running direct invocations (including processes started
outside systemd) and wait for them to finish; never kill them. Wait for any
already-running `lander-baseline-promote.service` invocation to finish on its
own; do not stop or kill it. If another service trigger is configured, stop and
review the cutover.

Run the tracked single-shell wrapper, passing the full reviewed source and
installed SHA-256 values in that order:

```sh
scripts/hil/adopt-baseline-auto.sh REVIEWED_SOURCE_SHA256 REVIEWED_INSTALLED_SHA256
```

The wrapper takes the Powerboat-local `~/fes-hil/hilq-state/baseline-auto-adopt.lock`
for the whole cutover, records both timer states, stops only timers that were active,
runs a dry-run and then applies the same hash-bound install, and restores each
previously active timer on exit, interruption or termination. It reports a
failure if restoration fails. A timer that was inactive stays inactive. If a
service or timer is active, a job is pending, or a direct poller is found once
the timers are stopped, the installer refuses immediately; it never waits for
or stops an active promotion. The installer repeats those checks under the
non-blocking operation lock immediately before atomic replacement, preserves a
timestamped verified backup, and refuses changed source or installed hashes.
The exclusive window remains necessary because it cannot prevent a manual
start after the final check. Neither script changes `baseline-auto.json`, clears
failure latches, or contacts a kit. Existing timer runs use the new script on
their next invocation. Inspect the next timer's log and current
baseline receipt; a successful installation is not itself a promotion or a kit
smoke pass. Retain the backup and existing candidate logs for recovery.
