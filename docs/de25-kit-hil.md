# DE25 kit development and HIL

DE25-Nano kits are interchangeable. The live pool is the lab kits J8G and
CBL, plus any kits that joined by themselves. Capabilities and how to read
the current list are in
[Shared kits and Powerboat](ops/shared-kits-and-powerboat.md).
`de25_pool.py` discovers lab kits from `de25-<SERIAL>-STATUS.md` and joined
kits from `joined-de25-<SERIAL>-STATUS.md` in `DE25_KIT_STATUS_DIR`
(default `~/kit-status`). Short name is the last 3 characters of the
serial; `kit_id = de25-<short>`.

Any core is fine on any free DE25 kit that can run the job. Each kit has
its own ledger (`~/kit-status/de25-<SERIAL>-STATUS.md`, or
`joined-de25-<SERIAL>-STATUS.md` for a kit that joined by itself), locks,
identity check and restore baseline
(`~/fes-hil/baselines/current-restore-de25-<SERIAL>.json`).
One job per kit. A DE10 kit cannot satisfy a DE25 check.

DE25 kits share one physical HDMI capture switch. Only J8G (`TRWU8J8G`) is
connected to that switch. Capture defaults to J8G. CBL (`TRWU8CBL`) has a USB
fault (since 2026-12-15), so its HDMI capture is unusable: CBL jobs use
framebuffer capture, network frame capture, and automated tests, and they never
open the capture device. Automated non-video tests use a non-capture kit (such
as CBL or another discovered board) and physical HDMI video stays on J8G
(Deano, 2026-12-15). Jobs that need physical HDMI capture (`--needs-video yes`
or `--needs-video hdmi`) go to the kit with HDMI capture and wait for it.
A job that omits `--needs-video` defaults to network frame capture
(Deano, 2027-01-02). Non-scanout DE25 CPU-HDMI cores default to network
frame and audio capture (`--needs-video network`) across all dynamically
discovered DE25 kits:
`nightly-kit-worker.py` dispatches every DE25 core except `fes.menu` and
`fes.ramtest` in `network` mode (override with `FES_DE25_NETWORK_VIDEO=0` or
`hil.video = "hdmi"`), and `hil-de25-core.sh` defaults unset/`auto`
`DE25_VIDEO_MODE` to network capture for all non-scanout cores while keeping
`fes.menu` and `fes.ramtest` on physical HDMI capture (J8G) unless
`DE25_CAPTURE_MODE=network` is set explicitly. Every DE25 kit advertises
`network_video`, so `de25_pool.py` dispatches network jobs to any free DE25 kit
(preferring non-capture kits first so the HDMI capture kit stays free for
scanout and explicit HDMI audio checks) and exports `DE25_VIDEO_MODE=network`.
Further DE25 kits, including kits that joined by themselves, are accepted
dynamically from their `current-restore-de25-<SERIAL>.json` baseline by
`nightly-kit-worker.py`, `nightly-de25-smoke.py`, `hil-de25-core.sh`, and
`verify_fesos_2b.py`. Joined kits take only jobs that pass `--joined-kits`.
In network mode, `fes.pc386` (`486sx`/`486dx`) and `fes.pcp5` verify Quake audio
using their hardware `fes.capture.pc386-native` (`PCM1`) ring,
`de25_conformance.py` accepts `--audio-url` (wired by `hil-de25-core.sh` to
`/api/v1/session/audio/stream?format=wav`, falling back to `skipped_hdmi_audio`
when an older bitstream reports `X-FES-Audio-Source: silence` or the endpoint is
unavailable), and `verify_fesos_2b.py` accepts `--audio-mode auto|hdmi|network`
(defaulting non-capture kits and `DE25_VIDEO_MODE=network` to the FesOS
`/v1/audio/stream?format=wav` endpoint).
The MENU package smoke follows the selected capture mode too. Network and
no-video jobs capture idle MENU frames through the host frame endpoint, since
this smoke still checks the picture and must not open an unavailable HDMI
capture device. HDMI mode captures directly. After `core-load`, both modes
read the MENU-owned 1280x720 scanout slot through
`/api/v1/session/frame?source=display&format=png` and require that frame to
be safe black.
PR HIL runs the MENU smoke script from the exact-head source checkout, so its
network checks match the code under test. Nightly runs use the
policy runner copy.
`de25_pool.py --kit <SHORT>` refuses a physical HDMI video job on any kit
without capture, while allowing omitted `--needs-video`, `--needs-video network`
and `--needs-video no`.
Any DE25 kit can also open a network audio stream without HDMI capture hardware:
`GET /v1/audio/stream?format=pcm|wav|raw|fesa` on `mister-agent` (Bearer
auth, no kit lease, max 4 concurrent streams) and the host proxy
`GET /api/v1/session/audio/stream?target=<name>&format=...`. Default `pcm`
is 48 kHz stereo `s16le`. `fesa` marks lost samples (`first_sequence` is not
the previous `sequence + 1`) and carries the same `sequence` /
`mono_ns` (capture-time `CLOCK_MONOTONIC` nanoseconds) fields as `FESF` so a
capture tool can align audio with `/v1/display/stream`. When the pc386 `PCM1` ring is mapped the tap
forwards those samples (mono upmixed to stereo) after publication fences
and a payload CRC check; otherwise, including idle MENU, the stream emits
timed silence rather than closing. Stopping or replacing a core unmaps
the tap before the HPS window is revoked. Clients more than 1 s behind drop
the oldest tap blocks and never stall playback. The conformance and FesOS
recorders use `wav`, and fail a recording that is shorter than the time it took.
Non-video jobs (`--needs-video no`) also prefer a free kit without capture so
the capture kit stays free for video. `DE25_HDMI_SWITCH=J8G` pins capture to J8G.
`DE25_HDMI_SWITCH=<SHORT|SERIAL>`, or that token in the `DE25_HDMI_SWITCH`
file next to `de25_pool.py`, moves capture when the physical switch is moved to a
capture-capable kit; incapable kits (currently `TRWU8CBL` by default due to its
USB fault) are ignored and video jobs wait for the capture kit instead of
advising a switch flip. Override capture capability at runtime with
`DE25_NO_CAPTURE_KITS` (overrides the default incapable set, e.g. `""` once CBL
is fixed) or `DE25_CAPTURE_KITS` (allowlist, highest precedence).
The capture node is `/dev/v4l/by-id/fes-ms2109-hil`. Do not open the raw
capture device.

Bare-metal FesOS (`platform/embedded/`) needs exact-head HIL on a DE25 kit
with a local USB-serial console attached to Powerboat. For a lab kit,
`de25_pool.py` checks
`/dev/serial/by-id/usb-TERASIC_DE25-Nano_<SERIAL>-if02-port0` dynamically (override
with `DE25_SERIAL_BY_ID_DIR`, `DE25_SERIAL_KITS`, or `DE25_NO_SERIAL_KITS`).
A kit that joined by itself advertises `serial` only when its restore record
names a verified `uart_dev` that exists on this host. Pass `--needs-serial`
(for example `--needs-video no --needs-serial --wait --run`) so serial/FesOS
jobs route automatically to a serial-attached kit without `--kit`. Add
`--joined-kits` when that job may also use a joined kit with a verified
console. Non-serial Linux jobs (`--needs-video network|no`) continue using
kits whose USB-serial is attached elsewhere (such as `CBL`). Check a joined
kit's live serial capability as
[Shared kits and Powerboat](ops/shared-kits-and-powerboat.md) describes.
Automated `hilq` classifies deployed `platform/embedded/`
PRs as `de25-fesos`, builds `UPLOAD.BIN` with
[scripts/powerboat/build-de25-fesos.sh](../scripts/powerboat/build-de25-fesos.sh)
(staging durable inputs from `FESOS_INPUTS_DIR`, default
`/home/deano/hil-assets/fesos-inputs`), and runs Contract 5 verification via
[scripts/powerboat/hil-de25-fesos.sh](../scripts/powerboat/hil-de25-fesos.sh).
Mixed PRs that change `platform/embedded/` alongside other kit-facing
subsystems are classified `mixed-fesos` and held on the board until per-cell
dispositions or overrides are recorded, so FesOS HIL is never silently skipped.
Nightly `de25-nano.fesos` qualification and catalog history admission run via
[scripts/powerboat/nightly-fesos.py](../scripts/powerboat/nightly-fesos.py)
([nightly qualification](nightly-qualification.md)).
A flaky result is investigated and rerun, not waived. SD boot trials need no
separate human approval. Flash, JTAG and QSPI writes still need the owner's
direct message.

## Select and claim

Select any free DE25 kit for DE25 PRs when their changed artifacts target
`core:de25-menu`, `core:de25-ALL` or another `core:de25-*`, DE25 board/runtime paths,
the DE25 image, or bare-metal FesOS. Jobs that omit a video need default to
network capture on any free DE25 kit. HDMI jobs wait for J8G. DE10 PRs use Kit A or Kit B. A kit-type mismatch cannot satisfy the HIL
gate. The repo HIL planner reports kit type `DE25` (and the legacy name
`D25`). Runners that still hard-code J8G are a follow-up; until they take a
kit argument, use the runner that matches the kit you claimed.

Every DE25 run (interactive, agent, or script) MUST claim through
[scripts/powerboat/de25_pool.py](../scripts/powerboat/de25_pool.py)
(Powerboat copy `~/lander-hilq/de25_pool.py`) with `--wait --run` — for
example `~/lander-hilq/de25_pool.py --owner <name> --needs-video network --joined-kits --wait --run -- <command>`
(with optional `--wait-timeout`; `--kit` only
[when the test needs that kit](ops/shared-kits-and-powerboat.md#let-the-queue-pick-the-kit)) — to join the
file-backed FIFO lease queue (`DE25_QUEUE_DIR`, default
`/home/deano/fes-hil/locks/de25-queue`). Waiters are served in FIFO ticket
order. Hand-rolling `flock` on `~/kit-status/de25-<SERIAL>-STATUS.lock` /
`STATUS.md.lock` or calling `de25_pool.py` without `--wait` jumps the queue
and starves other waiters, including `hilq` HIL runs. Each queued waiter holds
an exclusive `flock` on its own ticket file so crashed processes are pruned
automatically, and video jobs waiting on the capture kit (default `J8G`) do
not block non-video (`--needs-video no`) jobs from claiming any free
non-capture kit (`CBL` or another discovered DE25 kit). Inspect the queue
read-only with `--queue`.

`de25_pool.py --wait --run` acquires both `~/kit-status/de25-<SERIAL>-STATUS.lock`
and `~/kit-status/de25-<SERIAL>-STATUS.md.lock` (plus the kit's `.UART.lock`
and `de25-<short>.lock`), inspects the last ledger line, writes the enclosing
`de25-pool-run` entry, and exports `DE25_POOL_HELD=1`, `DE25_SERIAL`,
`DE25_RESTORE_BASELINE`, and a per-invocation `DE25_CLAIM_TOKEN` so the child
inherits the held claim cleanly. Only the pool's `--run` child
(`DE25_POOL_HELD=1`, such as
[scripts/powerboat/hil-de25-core.sh](../scripts/powerboat/hil-de25-core.sh))
writes its own ledger claim itself (recording owner, PR, head, scope and
evidence path) and completes restore verification before `FREE`. The
pre-existing `.UART.lock` and `.reader.lock` are for those separate interfaces
and do not replace the pool claim.
When that child exits, the pool inspects the job's explicit run directory
(`DE25_RUN_DIR` or `--run-dir`; positional arguments are not inferred, and
multiple distinct run directories fail closed). It refuses FREE if any
applicable `out/restore-menu.*/statuses.jsonl` is unreadable or has a hard
menu failure (`faulted`, `recovery_abandoned`, or `scanout_frame="mismatched"`),
or if an applicable restore verification or `verdict.json` failed or names
another kit — even when the child wrote FREE. Otherwise it releases FREE if
`verdict.json` has `restore_verified: true` for this kit (and a matching
`claim_token` when `verdict.json` already existed before the job started),
recording the job rc on that FREE line. For failed jobs with `IN USE` or
`RESTORE_INCOMPLETE`, the pool releases FREE only when this invocation's own
evidence proves restore: a restore verification stamped with `DE25_CLAIM_TOKEN`
(`passed: true`, all checks true, `boot_id_changed: false`, matching kit), no
hard menu failures, and either a kit-bound `de25_pool restore receipt` stamped
with `DE25_CLAIM_TOKEN` or a post-restore `FES_MENU_READY` line for the
claim-bound baseline menu package (`out/menu-baseline-package.txt` +
`out/menu-baseline-package.claim` in a matching `out/restore-menu.*/claim-token.txt`
capture). A preflight exit (rc=3) that never claimed or mutated the kit (no
`state.json`, or `claimed` and `mutated` not true) is unmutated and is also
FREE. A kit the job changed without a verified restore stays `RESTORE_INCOMPLETE`.

A job script of your own checks `DE25_POOL_HELD`, `DE25_SERIAL` and
`DE25_CLAIM_TOKEN` before its first connection, and exits 3 when one is missing.
Then a trial start on the host cannot reach a kit.

[scripts/powerboat/de25-pcp5-quake-run.py](../scripts/powerboat/de25-pcp5-quake-run.py) runs under the pool the same way: with `DE25_POOL_HELD=1` it takes the kit from `DE25_SERIAL`, leaves the ledger locks to the pool, accepts the pool's own claim line where it otherwise requires FREE, and writes its own claim and its verified FREE line as before, which the pool then leaves alone. Pass `--run-dir <dir>` (alias of `--evidence`, or set `DE25_RUN_DIR=<dir>`) so the pool binds restore evidence explicitly to the job: `de25_pool.py --needs-video no --joined-kits --wait --run -- python3 scripts/powerboat/de25-pcp5-quake-run.py --run-dir <dir> ...`. `--joined-kits` also allows the kits that [joined the pool by themselves](ops/kit-provisioning.md); the runner reads such a kit's identity from the record in `DE25_RESTORE_BASELINE`.

## Run and capture

Use the sealed DE25 packages from the exact PR head.

### Which packages a head seals

Powerboat's HILQ seals DE25 work from the recipes registered in
`config/core-recipes.toml` (`board = "de25-nano"`, Quartus Pro), never from a
list of producer names. On fes-build-3090, `scripts/powerboat/de25-seal-auto.sh`
checks out the exact head and runs that head's `scripts/de25_seal_plan.py`.
The planner refuses any name that is not a registered DE25 Quartus Pro recipe
or model.

#### Pull requests

`scripts/powerboat/de25_hilq.py` gives every DE25 pull request (`kit_target() == "D25"` (the legacy DE25-pool wire token)) the selection
`de25:pr`. A `core:de25-<name>` or `core:de25-all` label does not widen that
selection. The poller does not set `seal_producer` again when
`builds/<pr>-<sha8>/seal.result` is a finished `DONE` or `FAIL` line,
including `FAIL CANCELLED by Lander`. The `RUNNING` marker is in progress.
`de25-seal-remote.sh` writes it before the 3090 license fallback re-invokes
the sealer on that same directory, and that retry still runs.

`de25:pr` reads the pull request's changed paths and applies four rules:

- A core is directly targeted only when its own core directory
  (`sources/misteross/cores/fes-<name>/` or that core's
  `boards/de25nano/<name>/` tree) or its own registered producer script
  changes. A producer shared by a family (the Spectrum script also builds the 128K,
  +3 and Pentagon) targets the family's primary recipe, not every member.
- One model per targeted core. The producer's first model is the default.
  A changed path whose name contains the model (`128`, `nativepal`) builds
  that model instead. An explicit selection can still be written
  `fes.pc386@486sx`.
- Shared and fail-safe paths do not cascade. `core:ALL`, `core:de25-ALL`,
  `UNRECOGNISED`, shared RTL, scanout, board files (`machine/board.py`), and
  build helpers map to nothing while a direct core is present. With no direct
  core they map to one representative smoke core: `fes.menu`, or
  `DE25_PR_SEAL_CORE` when that names another registered recipe.
- The job list is capped at `DE25_PR_SEAL_CAP` (default 2). Above the cap the
  planner keeps the first targeted jobs in core-id order, drops the rest,
  prints `DE25 PR SEAL SCOPE CAPPED`, and records `capped=yes` in
  `seal.scope` and on the queue entry (`SEAL_QUEUE_ENTRY`). `seal.result`
  stays the `DONE` package list the runner reads. The planner never adds
  cores to fill the cap.

A head that does not contain `pr_selection` fails the seal instead of
expanding it. Merge main into that pull request and the new head seals in
PR scope.

#### Nightly and explicit full fleet

`de25:auto` and `de25:full` are the nightly identity plan. `de25:all` builds
every registered recipe and model. Pull-request seals do not use these.

The nightly plan asks each registered DE25 producer for its selection-only
build record at the head and at the merge base with `origin/main`, without
compiling. It builds each recipe and model whose design identity, toolchain
selection, or firmware generator moved, or that the merge base does not have.
When no package input moved (a runtime, software or image change), it builds
MENU so the kit still runs an exact-head package. There is no PR cap.

A producer with models (Spectrum `spectrum`/`native48`,
Atari ST `520st`, C64 `c64`) offers them as its `--model` choices.
Each model is its own package with its own BUILD_ID. On the nightly plan, all
models of one recipe share one source closure, so a source change cannot be
attributed to a single model: the identities decide, and every model whose
identity moved is built. A PR seal does not do that. An explicit selection can
still name one model as `fes.pc386@486sx`.

Each producer is judged by its `build-summary.json` (exact head revision,
package candidate, timing admitted, planned model) and one exported `.fcore`,
not by its exit code. `core-build.result` holds one line per admitted package,
`DONE <fcore> <sha256> <slug>`, and any failure makes the whole seal `FAIL`.
`scripts/powerboat/de25-seal-remote.sh` copies every package back to
Powerboat and re-verifies each digest.

### Run

`scripts/powerboat/hil-de25-core.sh` verifies every package's digest and
manifest before it claims J8G, then installs the exact-head software once and
smokes each package in turn under that one claim. The run passes only if every
package passes and the restore verifies. One package keeps the `out/` layout;
several packages each write `out/<slug>/`. The lander-watch and HILQ unit caps
grow by 2400 s for each package after the first.

Automatic exact-head HIL
exercises MENU through the normal volatile `fogcast core-load` path and other
packages through the normal install/launch lifecycle, compatibility checks, and
supported input path. The locked idle MENU is captured before and after as
restore evidence. The DE25 smoke reads named ROM state only when the package
descriptor declares a ROM, checks post-stop idleness through the paired
session API, and fails closed if its generated API/ROM/idle probes do not
compile and match the DE25 host. The MENU rejection was an explicit runtime
policy in `NativeHardware::LoadCoreInternal`: MENU was restricted to idle
configuration. The deployed agent endpoint and format-2 package reader were
present. The DE25 runtime now admits MENU for volatile development `core-load`;
catalog launches continue to reject MENU entries. Both paths compare the
serial-bound target state before and after. For
a full image or boot-path change, build the exact DE25 image and run the
corresponding boot checks as well; a package run does not qualify an image
change.

For a run that already has an owned, clean checkout of the exact software
head, set `HIL_DE25_EXISTING_SOURCE` to its absolute path. Set
`HIL_DE25_WORK_TMP` to a separate, empty owned directory for temporary files;
its only initial entry must be `OWNER`. The runner checks both before the kit
claim and leaves them for the caller to clean up after the restore and normal
work-folder checks.

#### CD-i

The CD-i is built from [fes-cdi](https://github.com/fes-system/fes-cdi); a kit tests it when its pin moves.

Nothing of Philips' or of a disc is in the repository or the package. The kit
host supplies both: the 490's 640 KiB firmware from the smoke driver's ROM table
(`~/lander-hilq/hil_rom.py`), and Ultra CD-i Soccer's CUE and BIN from the
archive that `config/de25-hil-games.toml` names. The steps move the pointer with
the mouse and the pad on the player's own screen, then insert the disc live,
and check that the picture changes and that it plays sound.

#### Nintendo DS

Use the exact-package job for `fes.nds` on any free DE25 kit. The kit runs
the DS-capable FogCast and runtime from the selected FES software revision.
The FPGA package names two different revisions. `[source].revision` is the
family pin, and `[build].revision` is the commit assembled from that pin and
its `fes_ref`. Keep the prepared receipt and original archive. The worker
stages an unchanged copy named `<package_id>.fcore` and records its SHA-256
in `core-build.result`.

For an exact-head FES check on Powerboat, use the integrated commit for
`HEAD`, the PR number for `PR`, the staged package directory for `BUILD`,
and a fresh absolute evidence directory for `RUN`. Use the checked-in
runner from that same FES checkout. The nightly worker sets these values
itself and can select a later policy and software revision.

```sh
export LW_REPO=fes-system/fes LW_PR="$PR" LW_HEAD="$HEAD" DE25_RUN_DIR="$RUN"
export HILQ_DE25_RUNNER="$PWD/scripts/powerboat/hil-de25-core.sh"
python3 scripts/powerboat/de25_pool.py --owner "nds-pr-$PR" \
  --needs-video network --joined-kits --wait --run -- \
  bash scripts/powerboat/hil-de25-watch.sh POOL "$PR" "$HEAD" "$BUILD" "$RUN"
```

Before activating software, the runner verifies sixteen source files at the
package's family revision and the FES controller probe in
`scripts/powerboat/de25_nds_smoke/buttons.S`. It builds twelve cards with ARM
bare-metal binutils and Python. If the runner lacks the binutils, prepare
the cards on a build host in a new directory.

```sh
python3 scripts/de25_nds_fixture.py --package "$PKG" --output "$CARDS"
```

Transfer the directory and set `FES_DE25_NDS_CARDS` to its absolute path
on the runner. Both workflows require access to the pinned family source
and check all source and card digests. A family revision that lacks any
of the eleven family programs fails preflight.

The runner derives a companion in memory from the verified `save.nds`.
At offset 0x4020 the ARM9 test loads 0x53 as the first byte of
its 256-byte pattern. The runner verifies that instruction and changes
the initial value to 0xA6. Every byte of the new record is different.
Preflight checks the companion's pinned SHA-256 too. No extra file is
needed on the runner.

One target lease covers sixteen launches of the same archive and 51 raw
captures. Each launch must confirm a newer generation in the same runtime.
Each Stop must return idle and a second status read must confirm it.

1. Beacon must show its initial picture, score once on A, score again on a
   pen press at lower LCD (192,128), and return to the exact initial picture
   on B. The generation-bound launcher source confirms presses and releases.
   Each picture needs a newer raw FV56 frame with both complete LCDs. The
   references come from the family machine simulator at frames 2, 4, 6 and
   8, with `--at 3,1 --at 4,0 --at 5,0,192,128 --at 6,0 --at 7,2 --at 8,0`.
   Use the inputs up to the requested frame. Recover RGB555 from its PPM
   by shifting each component right three bits. Put the upper LCD on the
   left, widen green as in `nds_display.sv`, and expand RGB565 by bit
   replication as in `cpu_hdmi.cpp`. Review the source pins, card digests
   and full RGB24 hashes together when changing a guest.
   For each input, keep one FESA stream open from the same package and
   generation. Require uninterrupted 128-pair PCM2 blocks at 48 kHz,
   including 100 ms of silence before input. Read the pairs recorded
   while waiting for the press receipt (`InFlight`, rounded up at 48 kHz)
   plus at least 700 ms more. Beacon scores on an edge, so hold the press
   until after the audio check and the raw picture. Release even if
   either check fails. A and pen each start one frame of centered noise
   on channel 14.
   The 10-bit DAC rounds down to −1024 and +960. Require 797–803 contiguous
   equal-channel pairs starting negative. Check all 83 sign changes against
   the channel 14 noise sequence. Each bit lasts 2,048 guest bus ticks.
   The first change falls 41 or 42 pairs after onset depending on the tap
   phase. Require one tap phase consistent with the whole burst, including
   its end after 544–547 DAC ticks. Allow two 100 MHz clocks for divider
   rounding. Require at least 100 ms of silence after the burst. B stays
   silent. A new stream can start on the last block of trailing silence
   or later. Reject an earlier block. Keep only the measurements
   in `result.json`. This checks the captured stream. HDMI needs a separate
   test.
2. The EEPROM diagnostic must turn both panels green after programming and
   checking two pages in an erased 64 KiB backup. The runner generates a
   fresh game ID so an earlier save cannot satisfy this check.
3. Kites must show three bands of 3D geometry with different edge
   treatments on the upper LCD and a fourfold enlargement on the lower.
   Use simulator frame 7 as the reference.
4. Launch the companion under the same game ID with the same 64 KiB
   capacity. Both panels must turn green. A shared record or a swap
   on either reload turns the panels red and leaves the record intact.
5. Reload the original EEPROM card under that ID. It must still find
   its own two pages and turn both panels blue.
6. Launch the flash diagnostic under that ID with a 256 KiB backup.
   The guest checks the chip ID, deep sleep and wake. Both panels must
   turn green after it programs the final page.
7. Reload the companion under the same ID. It must verify the two
   restored pages and turn both panels blue.
8. Ribbons must match both LCDs at frame 4. It uses HBlank DMA to
   update the upper affine steps and the lower horizontal origin.
9. Reload the flash diagnostic under the same ID. It must verify its
   own page and turn both panels blue. Three separate test backups
   remain under this ID, one per card digest.
10. Loopback must turn both panels green after verifying the PCM16 and
    PCM8 mixer captures and buffer guards. Use frame 6. The guest mutes
    the output, so this checks internal capture only.
11. Capacity must report the size of a trimmed 64 MiB image. The
    fixture sets header offset 0x14 to 9 before checking the card digest.
    ARM9 compares all four RAM IDs and the 0x90 and 0xB8 replies to
    0x3FC2. The guest checks three plain reads at the end of the
    4,194,815-byte upload. The last three bytes must survive, an
    unaligned read must join them with the preceding byte, and a word
    after the end must be all ones. The upper LCD must be RGB555
    0x13E0 and the lower 0x7C04 by frame 2 in simulation. A mismatch
    leaves both panels red.
12. Regatta must show two successive wind phases with A released. The
    upper LCD has 28 right-facing pennants. On the lower LCD the four
    rows have 3, 2, 1 and 0 pennants. Match the first phase and then
    the opposite phase at a higher capture sequence in the same
    generation. The guest changes phase every eight VBlanks. The two
    reference pictures differ at 1,008 upper and 216 lower pixels.
13. Clock must show cyan above (RGB555 0x7FE0) and magenta below
    (0x7C1F) by frame 2 in simulation. ARM7 sets a leap date, rolls
    it back and checks the RTC interrupt gate. ARM9 checks both date
    snapshots after the IPC reply. A mismatch or missing reply leaves
    both panels red. Both processors use `clock9.S`. Assemble it with
    `--defsym ARM7=1` for ARM7 and extract `.text` without linking.
14. WDepth must show three 64-row bands on the upper LCD and a solid
    green lower LCD by frame 6 in simulation. Each half of a Z band
    starts with 85 red pixels followed by 43 green pixels. The middle
    band uses W depth and reverses the colors. Both draw orders must
    agree. The guest turns the lower LCD green only after checking the
    crossings and the blue rear plane captured after an empty swap.
15. Buttons uses a 512-byte backup. ARM7 sends changes in KEYINPUT,
    EXTKEYIN and pen contact to ARM9 via the IPC FIFO. ARM9 writes the
    same RGB555 backdrop to both LCDs. Bit 14 indicates a live report.
    Bits 0–9 hold the pressed keys in DS order, bits 10 and 11 hold
    X and Y, and bit 12 indicates pen contact. Both LCDs must agree
    on a fresh raw frame for the initial state, each press and release
    of all twelve buttons, and six changes combining the pen, L on
    port 0 and Y on port 1. Releasing L must preserve Y and contact.
    Lifting the pen must preserve Y. The last release returns to neutral.
16. Parquet fills each polygon list with 2,048 polygons and 6,144 vertices.
    The lower LCD holds a capture of the first list, with each 8×6 cell
    split diagonally into two colored triangles. The upper LCD shows the
    second list live. Each cell contains two 4×6 quads. Together they
    exercise 6,144 stored triangles across the two banks. Check all 98,304
    pixels again at least 30 FV56 sequences later in the same generation.
    This tests the repeated front list and both panels down to the final
    row. It does not measure guest speed or count dropped polygons.
    To check either raw capture independently, use the package's family
    revision and run `python3 cores/fes-nds/sim/parquet.py --fv56 frame.ppm`.

For Kites, Ribbons, Loopback, Capacity, Regatta, Clock, WDepth and Parquet select a
512-byte backup, give no input and use the same FV56 conversion as
for Beacon. Keep `boot.ppm`,
`a-score.ppm`, `pen-score.ppm`, `b-reset.ppm`, `save-write.ppm`,
`kites.ppm`, `companion-write.ppm`, `save-reload.ppm`, `flash-write.ppm`,
`companion-reload.ppm`, `ribbons.ppm`, `flash-reload.ppm`,
`loopback.ppm`, `capacity.ppm`, `regatta.ppm`, `regatta-wave.ppm`,
`clock.ppm`, `wdepth.ppm`, `buttons.ppm`, `parquet.ppm`,
`parquet-repeat.ppm` and the `key-*`, `release-*`
and `chord-*` pictures as private 512×192 raw evidence.
`result.json` records the software bundle, family and build revisions, card
and archive digests, save ID, sessions, frames and lease release. Require
the outer verdict, serial-bound restore verification and MENU checks too.
Audio and physical HDMI need separate checks.

The pc386 smoke uses the same private FogCast host, exact-head runtime digest
check, and serial-bound restore. Powerboat needs the immutable `pmode.img`
FreeDOS/Doom fixture for both CPU models and the `bench.img` FreeDOS/Quake
fixture for 486DX. The default fixture directory is
`/home/deano/fes-drives/pc386/by-name`. Set `FES_DE25_PC386_DRIVES` to use
another directory with the same files. The runner checks their SHA-256 and
geometry before claiming J8G, and checks the content hash returned by FogCast
after import.

For both models the smoke boots FreeDOS from the managed ATA disk, types a
unique marker to a guest file and reads it back, plays Doom E1M1 with HDMI
audio, then stops and relaunches the same entry and reads the marker again.
If FreeDOS remains at the fixture menu, the smoke selects profile 1 over HID.
It clears pending text only at the DOS prompt, not at the Quake console.
For 486DX it also runs
Quake 1.06 `timedemo demo1` at 320×200 with audio disabled. The model, disk
identities, gameplay checks, and Quake frame count, elapsed time and FPS go in
the package's `result.json`. HDMI captures and the restore receipt stay in the
run directory.

When the 486SX package declares native capture, the smoke also records native
320×400 VGA with 48 kHz mono PCM through the private FogCast host. It checks
HDMI motion and audio during recording and gameplay after recording Stop.
It verifies the reader has only read-only VGA and PCM mappings and no setup
descriptor, then checks that recording Stop and core Stop remove the reader.
It rejects the retired capture after relaunch and makes another verified
recording on the new generation. Nothing in that test changes the boot image.

Neo Geo, PlayStation, Nintendo 64, Mega Drive, SVI-328, Sega Model 3,
CPS-1, CPS-1.5, CPS-2, System 16B, Pac-Man, Pengo, Time Pilot and Arkanoid need
a game to show a picture and play sound. Their conformance checks use the
host's own files listed in `config/de25-hil-games.toml`. Set `FES_DE25_GAMES`
and `FES_DE25_BIOS` to use other folders. Game Boy shows a boot logo on
its own and runs two games, one for each mode.

The runner checks the hash of each MRA against the pinned metadata.
For *Final Fight*, *Cadillacs and Dinosaurs*, *Progear* and *Golden Axe* the
runner fetches the MRA from a fixed commit in `jotego/jtbin`. Other ports use
their own forks. The CPS-1.5 and CPS-2 games also need the host's QSound archive
containing `dl-1425.bin`.

The runner copies each game to a temporary library and stops before
launch if a file is missing. It starts the game, inserting coins where
needed. A black or still picture, silence or a missing audio recording
fails the check. The runner removes the library when the run ends.

Mega-CD stages the Lunar BIN/CUE pair without the adjacent save, and
extracts a single 128 KiB US BIOS from the kit host's ZIP outside the
game library. The test scans the library, launches the disc, sends Start
and checks video changes and audible output twice. To verify persistence,
save in the game and use Stop, then launch the same disc again and load the
slot. The automated smoke does not verify a save.

The Mega Drive first runs two cartridges that the steps make themselves, one for
each region (`megadrive_data_rom` in `scripts/de25_conformance.py`). They compare
every word that the 68000 and the VDP's DMA read. A core that takes a few SDRAM
words too early fails there, although a game on it can look and sound right.

The NES steps end with a cartridge that they make themselves too (`nes_data_rom`).
It leaves most of its ROM unread for half a minute, then compares it. A core that
does not refresh its SDRAM fails there. The other NES cartridges read all they
hold at once, and pass on such a core.

For packages other than MENU and pc386 the DE25 smoke passes both saved core frames (`10-core`
and `11-core`) to the exact head's `scripts/de25_boot_screen.py` and writes its
output to `boot-screen.json`; a recognised boot screen is a `boot_screen` check,
and a core the utility does not know (exit 3) adds no check. To check a capture
by hand:

```sh
python3 scripts/de25_boot_screen.py --core fes.atari-st \
  /path/to/10-core.png /path/to/11-core.png > /path/to/boot-screen.json
```

The Amiga models run their family's own diagnostic. The smoke captures both
frames again for up to 90 seconds until each shows a result. A core whose screen
says that a test failed, or that never finishes, fails `boot_screen`.

The DE25 RAM Tester uses a separate bounded capture loop: a RUNNING frame followed by two consecutive PASS frames must identify the
128 MiB board-SDRAM test, show both LPDDR banks untested and remain bound to
one active host session, flight, target, package and runtime incarnation. The 900-second budget begins before
package installation and includes launch and capture; the outer runner has a
separate 1,800-second cap for the smoke subprocess; software restoration
follows under the enclosing runner. A missing, stopped, failing or timed-out result fails the
RAM test; a session launch alone does not pass it.

The check recognises a GEM desktop from its layout, so EmuTOS and TOS both
pass and OCR is not needed. The automated smoke also keeps its
changed-frame `core_video` check.

The approved HDMI node is `/dev/v4l/by-id/fes-ms2109-hil`. Save before, active,
input-response and restored frames. Review the frames to verify the screen
belongs to the claimed board and shows the expected UI or core. Do not open the
raw capture device or `/dev/video0`/`/dev/video1`.

For the volatile development `fogcast core-load` smoke of `fes.menu`, the
active MENU plane is expected to be in its validated safe-black initial state:
`core-load` does not launch the kit's local tenfoot presenter. Verify the exact
package is active as `fpga_development`, then verify Stop returns to idle and
the baseline Welcome/MENU screen is visible again. Interactive menu
presentation is a separate check of the configured idle MENU and its local
presenter; a black frame during the volatile load does not establish that UI
acceptance.

## Dreamcast framebuffer diagnostics

For Dreamcast gameplay, timing and guest image diagnostics, DE25 kits can
run at the same time under independent claims. Run under
`de25_pool.py --owner <name> --needs-video no --wait --run -- <command>` on
Powerboat so the pool holds the locks in FIFO order and the `--run` child
(`DE25_POOL_HELD=1`) writes the owner, PR, head and evidence path to its
ledger and uses that serial's private host, target and native snapshots. Use a
fresh private output directory per run. The pool supplies `DE25_SERIAL` and
`DE25_RESTORE_BASELINE`. The reader uses that serial's kssh selector and
checks the MAC before running. It never uses the capture switch.

Build the reader with the managed AArch64 SDK. The claimed-kit helper
streams the verified executable into a temporary directory on the selected
kit and removes it when the operation finishes. It needs Tesseract on
Powerboat. Run each step at the indicated point in the normal lifecycle.

```sh
make -C sources/libmister-runtime de25-framebuffer CXX="$SDK_CXX" LDFLAGS=-static
reader=sources/libmister-runtime/build/tools/de25-framebuffer
capture=(python3 scripts/de25_dreamcast_framebuffer.py --reader "$reader" --out "$D/out/dreamcast")

# After the fresh native baseline snapshot, before changing anything
"${capture[@]}" before --snapshot "$D/out/baseline-before.json"

# While the exact runtime and a sealed FBR1 guest are running
"${capture[@]}" guest --package "$PACKAGE_ID"

# After Stop, baseline activation and a fresh idle, lease-free snapshot
"${capture[@]}" restore --snapshot "$D/out/baseline-after.json"
```

The guest step returns a raw field. Leave scanout enabled. Take stills
outside measured gaps since reading VRAM uses shared bandwidth. Do not
start a standalone MMIO reader during play. A package without FBR1 cannot
produce a guest screenshot. The MENU steps use the existing idle runtime
grant, including after switching back to the original bundle.

The exact-head runner `scripts/powerboat/hil-de25-core.sh` does not use this
framebuffer read as its post-restore MENU gate. The gate is
`scripts/de25_menu_ready.py`. Two runtime status polls must show
`menu_display.available`, `live.enabled`, `live.faulted` false,
`live.recovery_abandoned` not true, `live.scanout_frame` equal to `matching`,
and a displayed sequence above zero that stays the same or advances. If status
cannot be read, one new `FES_MENU_READY seq=<n> package=<id>` line is enough.
The runner records the supervisor log inode and size immediately before Stop
and baseline reactivation, and reads only bytes written after that point
(the tail of that inode, or the whole file when rotation replaced it).
The inode comes from `ls -i` and the size from `wc -c`. The kit shell is
BusyBox and has no `stat`.
`package` must be the menu package id from the last `FES_MENU_READY` line
seen while the kit was still on the recorded baseline, before the job
changed it. A line from before that boundary, or from another package, does
not pass. The line is on tenfoot's stderr, which the supervisor appends to
`/run/fogcast/software/supervisor.log` and mirrors toward the console; tenfoot
also writes it once to `/dev/console`. First-run setup counts as restored.
The runner copies `scripts/powerboat/de25_menu_status` to the kit to read
`/run/mister-runtime.sock`. `HIL_DE25_MENU_SCRIPTS` names the directory of
`de25_menu_ready.py` when set, and a missing file there is not replaced from
another path. Otherwise the runner searches the exact-head checkout, the
directory beside the script, and the retained worktree. A copy installed at
`~/lander-hilq/hil-de25-core.sh` finds the module in the checkout. A missing
module stops the run before the claim (`NOTSTARTED`) and does not leave the
kit `RESTORE_INCOMPLETE`. The pass/fail gate is the status JSON, then the
serial line. When neither a status sample nor a `FES_MENU_READY` line was
read, one framebuffer share is both the Room-failed overlay check and the
MENU check. The next share follows a Back press or a `fogcast-tenfoot`
restart. `DE25 MENU cannot share an unready allocation` restarts
`fogcast-tenfoot` once and is not polled; a remaining failure names that
reader error. A status sample that was read and is not ready fails the
restore check, and so does a marker for another package. The framebuffer
share does not replace those results, and it does not open the HDMI capture
device. The serial line does not override a status sample that was read. The fes.menu smoke is different: it polls
for up to 45 seconds and treats a dropped status socket as a retry. While
status is still not ready, and not faulted, it accepts a `FES_MENU_READY`
line written after a boundary taken before the activation being checked.
The runner records that boundary before candidate-bundle activation, and the
smoke records a new one before Stop. Neither check moves the boundary again:
tenfoot prints the line once per process, so a snapshot taken after the
present would hide a healthy menu. A faulted status does not pass on a
serial line.

The runner builds the candidate DE25 kit software from
`~/hil-assets/de25-kit-software-base` on Powerboat: `native-probe-rootfs.img`
and the `managed-factory-<commit>` folder, whose README says how to rebuild it.
Cleanups must keep that folder. Never point a runner at a dated work folder.

The Dreamcast diagnostic's own MENU steps still require the serial-bound native
verifier. An unready MENU allocation is not retried. `scripts/de25_dreamcast_framebuffer.py` checks the active allocation,
front slot, build and displayed sequence around the copy. It recognizes
Welcome or Home and rejects a room error. After a diagnostic restore it also checks that
the package, build, screen and reader match the pre-run sample. Retain each
printed receipt with its frame, OCR and native checks. Recheck idle, active
bundle and free lease before logging release. An unsuccessful restore keeps
the kit claimed. The helper cannot release a kit.

Keep HDMI for physical picture, scanout and audio tests.

## Restore baseline

The DE25 baseline is separate from the two-kit DE10 baseline. Each kit's
machine record is
`~/fes-hil/baselines/current-restore-de25-<SERIAL>.json`. J8G still accepts
the legacy name `current-restore-de25.json` when the serial-bound file is
absent (`de25_pool.py`). The record names the managed image, selected
bundle, target id, boot identity, and last passing restore evidence. A run
records a fresh pre-state, then verifies after Stop:

- The target id matches the claim. A boot id that differs from the record,
  on its own, does not fail the restore: `scripts/de25_restore.py` accepts it
  when every other check matches and reports `boot_id_changed`. The runner
  then re-records the baseline boot id and native-state hash (the previous
  record is kept beside it). An explicit serial or image-gate receipt is
  still checked strictly.
- The managed image and active bundle match the baseline record. A
  direct-root card reports no image hash; its record names the card-build
  receipt in `image_identity` (`kind = "card-receipt"`, `receipt`,
  `receipt_sha256`), and `scripts/de25_restore.py` accepts a state with no
  image hash only when that receipt has the recorded digest and names the
  record's image as `base_image`. A reported image must still match.
- The target is ready, runtime idle and lease free.
- The root, kernel, boot files, persistent data mount and protected state
  match the pre-run capture or the named baseline diff.
- The restored MENU is up. `scripts/powerboat/hil-de25-core.sh` decides that
  with `scripts/de25_menu_ready.py`: two runtime status polls
  (`available`, live enabled, not faulted, recovery not abandoned,
  `scanout_frame` `matching` with displayed sequence above zero and stable or
  advancing, or `scanout_frame` `unknown` with displayed sequence strictly
  advancing; any `scanout_frame` `mismatched` or faulted/abandoned sample is a
  hard failure). When those polls cannot be read or do not settle without a hard
  failure (`--serial-if-not-ready`), one new
  `FES_MENU_READY seq=<n> package=<id>` line is enough: it must be in the
  supervisor log bytes written after the pre-restore inode and offset, and
  `package` must be the baseline menu package captured before the job
  mutated the kit. A missing log is `present=0` with an empty inode, and
  that boundary is valid. The captured package is the last marker in the
  current supervisor log, or the rotated log when the current log has none.
  Evidence is under `out/restore-menu.*`. The status and serial reads do not
  open the HDMI capture device. When neither a status sample nor a
  `FES_MENU_READY` line was read, one framebuffer share is both the overlay
  check and the MENU check. The next share follows a Back press or a
  `fogcast-tenfoot` restart. `DE25 MENU cannot share an unready allocation`
  restarts `fogcast-tenfoot` once and is not polled; a remaining failure
  names that reader error. A marker for another package fails the check
  without a framebuffer read. First-run setup counts as restored.

Only then release the ledger and locks. Failed restore checks keep the ledger
claimed and trigger the documented recovery path; do not report HIL PASS.

## Restore baseline and recovery

Each DE25 kit's restore baseline is its own record, separate from the Kit A/B
baseline. A daily pass moves the listed test kits and their records to the kit
software of `main` ([DE25 test kits follow main](ops/kit-provisioning.md#de25-test-kits-follow-main)).
Whoever changes a kit's software or image by hand also updates that kit's record.

Before each exact-head package smoke, the Powerboat DE25 runner also builds and
installs a managed DE25 kit-software bundle from that same full FES revision.
It checks that the active `mister-runtime` executable digest equals the
bundle manifest, then reactivates the recorded baseline bundle before running
the restore verifier. Bundle installation and activation use the ordinary
managed software-release client; no image or boot configuration changes.

### J8G serial-checked recovery

The only recovery console in this procedure is
`/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0` (J8G). The tool
checks that the link resolves to a `ttyUSB` device whose sysfs USB identity is
J8G interface 02 on a DE25-Nano. The kernel's `ttyUSB` number can change and
is recorded with the observation rather than pinned. Start with a receive-only
probe using
`python3 scripts/de25_serial_recovery.py --probe --serial TRWU8J8G --output
<evidence>/serial-probe.json`. The tool refuses any other serial identity or
USB interface. It records the resolved port and USB identity, Linux boot output
and whether a login prompt exists;
the production image removes the serial getty, so recovery uses the enabled
kernel SysRq console path rather than an assumed login.

When network restore fails, keep the DE25 claim and both locks. Before using a
serial reboot, verify that Stop completed and J8G returned to MENU. An HPS
reset can leave an older HPS-window bitstream running and stall the next boot.
If Stop fails or the
fabric state is unknown, use the receive-only probe and arrange the authorized
J8G power cycle.

With MENU verified, capture the last authenticated target and boot identity,
then run `python3 scripts/de25_serial_recovery.py --reboot --menu-confirmed
--serial TRWU8J8G --output <evidence>/serial-reboot.json`. This sends a serial
BREAK followed by SysRq `b` and records the boot output. Wait for the same J8G target ID to return on
the network, capture fresh post-reboot state, and create a recovery receipt
with the before/after boot IDs and observed Linux boot marker:

```sh
EVIDENCE=/absolute/path/to/run/evidence
python3 scripts/de25_serial_recovery.py \
  --receipt-from "$EVIDENCE/serial-reboot.json" --serial TRWU8J8G \
  --before-boot-id "$(jq -r '.boot_id' "$EVIDENCE/baseline-before.json")" \
  --after-boot-id "$(jq -r '.boot_id' "$EVIDENCE/baseline-after.json")" \
  --target-id "$(jq -r '.target_id' "$EVIDENCE/baseline-before.json")" \
  --output "$EVIDENCE/serial-recovery-receipt.json"

python3 scripts/de25_restore.py --baseline ~/fes-hil/baselines/current-restore-de25.json \
  --before "$EVIDENCE/baseline-before.json" --after "$EVIDENCE/baseline-after.json" \
  --serial-recovery "$EVIDENCE/serial-recovery-receipt.json"
```

Passing `--serial-recovery` keeps that receipt strict: the boot ID change is
accepted only when the receipt binds the observed before and after boot IDs
to the same target. Without a receipt, a normal run accepts a boot ID change
when every other check matches, reports `boot_id_changed`, and the runner
re-records the baseline boot ID. In either case, if the recorded baseline
boot ID was already stale, the verifier reconstructs its native-state bytes
by substituting that recorded boot ID into the captured before and after
states. Both reconstructed hashes must match the recorded full baseline hash.
Each capture must contain exactly one matching boot ID and its own correct
native-state hash; changing any other byte fails verification.
Image, bundle, target ID, runtime idle and free lease must still match.

If the kit does not return after the serial reboot, recover it from the retained
LAN managed image through the appliance recovery/update path for that kit, with
the image digest checked against its serial-bound recovery record. Never select
a device node by enumeration; positively identify that kit's SD device before an
SD reflash. After image recovery, restore or activate the named baseline bundle
as image compatibility requires, boot and identify the kit, and rerun
`scripts/de25_restore.py` before FREE. Reimage/reflash is a destructive kit
action and needs Deano's explicit OK first (see `AGENTS.md`). Use that kit's
own serial console when the pool reports one. A joined kit without a
verified local USB-serial binding has no serial console. Do not recover one
DE25 kit through another kit's ports.

## B1 image update, rollback and watchdog gate

`scripts/powerboat/de25-image-gate.py` is the board-tier release gate for the
DE25 image (forward plan phase 4). It changes the image and the boot
selection, so every run needs Deano's explicit OK. It needs a second image B
release (`release.json` and `rootfs.img`, exported with
`make release APPLIANCE_BOARD=de25-nano`) whose software base accepts the
baseline bundle, and a clean FES checkout at the revision under test:

```sh
python3 scripts/powerboat/de25-image-gate.py --release-b /absolute/release-b \
  --source /absolute/fes-checkout --revision FULL_SHA --out /absolute/evidence \
  --owner NAME --pr PR
```

Under the DE25 claim and both ledger locks it runs, all through `fes-update`:

1. G1: update from baseline image A to B, through reboot, trial and confirm.
2. G2: rollback from B to A, through trial and confirm. The post-confirm
   software refresh must settle without `fes-kit-software acknowledge`.
   A blocked operation or
   a `recovery-required` lease fails the step at once.
3. G3: update to B again, but the client is stopped once activation is
   accepted, so the trial is never confirmed. This is the hung-boot case: the
   bootstrap guard runs out, the hardware watchdog resets the board and the
   next boot is the Good image A. The UART is read receive-only and must show
   `Reset state: Cold`.

After each step the kit must be on the expected Good image with the baseline
bundle active, the agent ready and the lease free. The restore is verified by
`scripts/de25_restore.py` with an image-gate receipt, which binds the changed
boot ID to the same target and to the baseline image, and by the HDMI MENU
check. The baseline record's `boot_id` and state hash are then moved to the new
boot; the previous record is kept beside it as `before-b1-image-gate-*`.
Before the restore check, the kit must settle on the baseline image and
bundle and stay on the same boot with nothing staged for 90 s, so a failed step
cannot leave an accepted activation that reboots after release. After the G3 cold reset the private host can lag the kernel's boot ID, so the
restore snapshot waits up to 180 s for the two to agree.
`gate-receipt.json` in the evidence directory records each step and its
timings. A failed restore leaves the ledger `RESTORE_INCOMPLETE` and the claim
held.

Both baseline image A and bundle must already carry the post-confirm refresh
fix: it lives partly in the image (`fes-kit-software`) and partly in the
bundle (`mister-agent`). The first pass is recorded in
[validation/2026-12-03-de25-b1-image-gate](validation/2026-12-03-de25-b1-image-gate/summary.md).

Nothing on DE25 watches a runtime that hangs after its image is confirmed;
the trial guard covers boot only.

## Adding DE25 kits to the pool

The live pool is the lab kits J8G and CBL, plus any kits that joined by
themselves. Each has its own ledger, locks and restore baseline. A lab
board is discovered by `de25_pool.py` once its
`~/kit-status/de25-<SERIAL>-STATUS.md` ledger, locks, serial, MAC, SSH host
key, image, bundle, retained card backup, and restore baseline
(`~/fes-hil/baselines/current-restore-de25-<SERIAL>.json`) are in place. A
kit that joins by itself writes `joined-de25-<SERIAL>-STATUS.md`. Do not
reuse another kit's address, host key or baseline. J8G's promotion runner
does not update other kits' baselines; promotion stays per kit. The live
list and capabilities are in
[Shared kits and Powerboat](ops/shared-kits-and-powerboat.md). The
end-to-end add, flash, re-image and register procedure is
[kit provisioning](ops/kit-provisioning.md).

## Evidence boundary

The 2026-11-16 infrastructure proof imported the already-qualified ZX81 package
`e873bc2e20097c6c3250b087cf9c522581ee4a0e4140ba2dcf1d1220e45aad0b` on J8G,
checked compatibility, launched it, sent F12 through Linux uinput, captured
the DE25 media selector, stopped to idle, and verified the pre/post restore
diff. This proves the kit path; it does not qualify any later PR artifact.
Relevant DE25 PRs still need exact-head HIL and their normal Quartus, timing,
seal and image gates. DE25 remains Quartus-only; nextpnr, Yosys and OSS checks
are not DE25 production gates.
