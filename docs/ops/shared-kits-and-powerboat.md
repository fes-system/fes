# Shared Kits and Powerboat

Policy root: [AGENTS.md](../../AGENTS.md). This is the only copy of these
rules. Decided by Deano, 10 Dec 2026. Adding a kit, writing or replacing
its SD card, updating Linux or FesOS, promoting a baseline and rolling
back: [kit provisioning](kit-provisioning.md).

Outside agent sessions have ignored these rules. Obey them.

Kits of the same type are equivalent. Any core is fine on any kit of that
type, whichever one is free.

This page is the pool description. Other guides point here. The live set
changes, so take the current kits from `de25_pool.py` (run it with no
arguments, or with `--queue`), from the files in Powerboat `~/kit-status/`,
from `kit_hold.py status`, or from the kit board at
`http://192.168.10.202:8099/`. Do not copy a kit count or a closed list
into a script or a document.

- DE10-Nano: Kit A and Kit B (`kitA-STATUS.md`, `kitB-STATUS.md`).
- DE25-Nano lab kits, registered by hand:
  - J8G (`TRWU8J8G`, `de25-TRWU8J8G-STATUS.md`): serial console, and the
    only DE25 kit with HDMI capture.
  - CBL (`TRWU8CBL`, `de25-TRWU8CBL-STATUS.md`): serial console, no HDMI
    capture (USB fault), automated jobs only.
- DE25-Nano kits that [join by themselves](kit-provisioning.md#kits-that-join-by-themselves)
  through `scripts/powerboat/kit_join.py` when developer mode is on.
  Their ledgers are `joined-de25-<SERIAL>-STATUS.md`. More can join or
  leave at any time; take the live list from the sources above. A joined
  kit has no HDMI capture. It has a serial console only when its restore
  record names a verified `uart_dev` that exists on this host
  (`kit_join.py` binds that console automatically). It takes only jobs
  that pass `--joined-kits`. A `--needs-serial` job may use a joined kit
  only when that verified console is present. An unnamed job also needs
  `--joined-kits`; naming the kit with `--kit` is enough for that one kit.
  The pool respects its holds.

Never substitute across types. A DE10 pass does not satisfy DE25, or the
reverse. Each kit keeps its own claim ledger, locks, serial-bound identity
check, card-write guard and restore baseline. One job per kit at a time.

| Kit | Kind | Serial console | HDMI capture | Pool jobs |
| --- | --- | --- | --- | --- |
| J8G | lab | yes | yes | any; HDMI jobs use `--needs-video yes` |
| CBL | lab | yes | no | serial jobs, and network or no-video jobs |
| joined (any kit that joined by itself) | joined | when a verified USB-serial binding is present | no | `--joined-kits`; `--needs-serial` only with that binding |

To check a joined kit's live serial capability on Powerboat, read
`usb_serial` and `uart_dev` in
`~/fes-hil/baselines/current-restore-de25-<SERIAL>.json` and confirm that
`uart_dev` exists. A pool query without `--run` is also read-only:
`~/lander-hilq/de25_pool.py --needs-video no --needs-serial --joined-kits --kit <SHORT>`
prints that kit as `selected` only when it is free and has a live serial
console. After a claim, the job sees `serial` in `DE25_CAPABILITIES` and
the bound path in `DE25_UART_DEV`. A joined kit with no binding, or whose
bound device is missing, cannot take a serial job.

HDMI capture is only on J8G. Jobs that need it pass `--needs-video yes`.
Network frame capture (`--needs-video network`) works on any DE25 kit
running the FES runtime, including CBL and joined kits. A job that omits
`--needs-video` defaults to network capture. Non-video jobs
(`--needs-video no`) prefer a kit without HDMI capture. HDMI jobs go to
J8G and wait for it. Moving capture
to another capture-capable kit requires the owner to flip the switch by
hand and set `DE25_HDMI_SWITCH`. The capture node is
`/dev/v4l/by-id/fes-ms2109-hil`. Do not open the raw capture device.
The node keeps that name although J8G now feeds a ShadowCast 3 (USB 3,
1080p60, ALSA card `S3`).

## The kit board

The page at `http://192.168.10.202:8099/` is drawn by
[`scripts/powerboat/kit_status.py`](../../scripts/powerboat/kit_status.py). It
only reads: it takes no lock and writes to no ledger and no kit.

- **A held kit** shows who holds it in the pool and why. Only `kit_hold.py release`
  ends that hold. The hold button on the kit is a separate one.
- **Kits that want to join the pool** lists each kit that the last `kit_join.py`
  pass refused, with its address and the reason. It is absent when there is none.

On Powerboat the script is installed as `~/bin/kit-status`, which also prints the
same state in a terminal. Three user units from
[`scripts/powerboat/systemd`](../../scripts/powerboat/systemd) go to
`~/.config/systemd/user/`: `kit-status-html.timer` starts
`kit-status-html.service` every minute, and `kit-status-web.service` serves the
page. Change the script here first, then install the merged file: keep a dated copy
of the old one, write the new one beside it and rename it into place.

The kits' SSH password is not in the script. It reads the file
`~/.config/fes/kit-login` (one line, mode 0600). Create that file before the first
install; without it every kit shows as unreachable unless its SSH key works.

## Let the queue pick the kit

Decided by Deano, 24 Dec 2026. Do not name a kit unless the test really needs
that one. A job that names a kit waits for it while others stand free, and can
hold J8G from the jobs that need HDMI.

Say what the job needs instead:

| The job needs | Pass |
| --- | --- |
| HDMI capture | `--needs-video yes` |
| Pictures or sound over the network | `--needs-video network --joined-kits` (omitting `--needs-video` also selects network capture) |
| Serial console | `--needs-video no --needs-serial --joined-kits` |
| Neither | `--needs-video no --joined-kits` |

Leave out `--joined-kits` for a job that changes the image, the boot files or
the flash. Without it the job never gets a kit that joined by itself. A job
that needs the serial console may still pass `--joined-kits`; the pool then
also considers a joined kit whose verified USB-serial console is attached to
this host.

Name a kit (`--kit`) only when another kit cannot give a valid result:

- the fault under test shows only on that kit;
- the work is on the kit itself: recovery, image, card or baseline;
- a before and after comparison has to stay on one kit. Let the queue pick the
  first run's kit, then name that one.

Write the reason in the PR or the job notes. These are not reasons: it was used
last time, an example names it, it has HDMI capture, or the script knows only
that kit. For the last one, fix the script.

A job script must work on whichever kit it gets. Read the kit from what the
pool exports (`DE25_SERIAL`, `DE25_KIT_ID`, `DE25_RESTORE_BASELINE`), not from a
table of serials, addresses or MACs. In bash,
`~/lander-hilq/kits/kssh "${DE25_SERIAL: -3}" <command>` reaches any of them. The
status file of a kit that joined by itself starts with `joined-`.

DE10 works the same way: use Kit A or Kit B, whichever is free.

## Rules

Bare-metal FesOS (`platform/embedded/`) needs exact-head DE25 kit HIL, the
same as Linux. A flaky result is investigated and rerun, not waived. QEMU,
host tests and DE25-Nano cross-builds stay the CI lane. SD boot trials need
no separate human approval beyond the kit claim. Flash, JTAG and QSPI writes
still need the owner's direct message as approval (`source` =
`direct-user-message` on that exact plan). The current uploader is still
CBL-specific; giving it a kit argument is a follow-up.

1. MUST claim the kit before you touch it, and log the result when you
   finish. There is no separate Powerboat host claim.
   - DE10 kits: record owner, PR, and start time in
     `~/kit-status/kitA-STATUS.md` or `kitB-STATUS.md`.
   - DE25 kits (`~/kit-status/de25-<SERIAL>-STATUS.md` for a lab kit,
     `~/kit-status/joined-de25-<SERIAL>-STATUS.md` for a kit that joined
     by itself; live list as described above): every
     DE25 claim MUST go through `scripts/powerboat/de25_pool.py` (Powerboat
     copy `~/lander-hilq/de25_pool.py`) with `--wait --run`, for example:
     `~/lander-hilq/de25_pool.py --owner <name> --needs-video network --joined-kits --wait --run -- <command>`.
     Waiters are served in FIFO ticket order; a hand-rolled `flock` claim on
     the `STATUS` locks or a `de25_pool.py` call without `--wait` jumps the
     queue and starves other waiters, including `hilq` HIL runs. Inspect the
     queue read-only with `--queue`. Only the pool's `--run` child
     (`DE25_POOL_HELD=1`) writes the ledger claim itself; the pool holds the
     locks and records the enclosing `de25-pool-run` claim and `FREE` /
     `RESTORE_INCOMPLETE` release.
   That log is the single source of truth. NEVER take a kit that is leased
   or claimed by someone else. NEVER use a Slack reservation, and NEVER
   require a person to be present.
2. Take any free kit of the required type; do not name one
   ([when you may](#let-the-queue-pick-the-kit)). Restore that kit's own baseline
   when you finish. DE25 restore follows [the DE25 kit HIL guide](../de25-kit-hil.md).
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

   A claim that cannot end FREE ends in one of two states, and they mean
   different things:
   - `HELD` is a deliberate keep-out: bench or card work, a physical test,
     an operator investigation. Set and clear it only with
     `~/lander-hilq/kit_hold.py` (repo: `scripts/powerboat/kit_hold.py`):
     `kit_hold.py hold KIT --owner NAME --reason TEXT [--for 4h | --until ISO]`,
     `kit_hold.py release KIT --owner NAME (--unchanged | --verified EVIDENCE)`,
     and `kit_hold.py status` to show every kit's state. Every scheduler
     treats HELD as not free, exactly like a claim. An expired hold stays
     HELD and `status` flags it EXPIRED. Releasing someone else's hold needs
     `--force`. `--unchanged` re-issues the FREE heading the kit had before
     the hold, and is refused if the kit was not FREE then. Otherwise verify
     the baseline and pass the evidence with `--verified`. The tool refuses
     while any of the kit's locks is held by a running job.
   - `RESTORE_INCOMPLETE` means a job changed the kit and could not prove it
     is back on its baseline. Only a runner or a recovery that found that
     state writes it. NEVER write RESTORE_INCOMPLETE as a hold or a
     "keep out" note; use HELD.

   The DE25 exact-head runners re-record the baseline's boot ID on their own
   when a legitimate reboot is the only difference from the record (same
   kit, serial, MAC, target, image, bundle and native state; agent ready,
   idle at the MENU with no core, lease free). The record is backed up as
   `<record>.before-boot-rerecord-<run>-<UTC>.json` and the kit's status
   file gets a `- … baseline boot ID re-recorded … old -> new` line. Any
   other mismatch still stops the job before it changes the kit.

4. MUST keep Kit B's `u-boot.txt` line `usb-storage.quirks=152d:0583:i`.
5. Destructive actions need Deano's explicit OK: reimage, an image or
   boot-config change, killing other people's processes, and closing PRs.
6. These stay pre-approved: deleting old images (keep the running image
   and the previous one), SD reburn, and bundle install-then-restore.
   Never delete a factory or known-good rollback image. Before an SD
   reburn, verify the device path is that kit's SD card. Pre-approved does
   not mean needed: [running a core](../run-a-core.md) never needs a reburn.
7. NEVER use broad `pkill` or `killall` patterns on Powerboat (for example
   `pkill -f run.sh`). Kill only PIDs you started. Give your scripts
   distinctive names.
8. NEVER run interactive OAuth or browser logins on Powerboat. Its harness
   `BROWSER` setting makes `xdg-open` loop and fork-bomb the host.

Firmware, ROMs, media and software may be placed on either kit of the right type. Use the
applicable kit lease and supported install, activation or media-delivery path;
these rules do not require keeping those artifacts on a host or Powerboat.

GPU jobs follow the [Shared GPUs](shared-gpus.md) section.

Verilator builds and simulations on Powerboat and the other listed build
hosts go through the Verilator queue. For a pushed commit, dispatch with
`python3 scripts/verilator_jobs.py remote --host auto -- ...` from
`sources/misteross`. Use `verilator_jobs.py run` only for uncommitted bytes, a
local tree, or a job that must stay on this host. Do not run raw unleased
`verilator` or `V*` simulation binaries on Powerboat: those jobs share the
host with Quartus, the kits and Deano's harness. `fes-hetzner` is preferred
when it has Verilator and capacity; Verilator 5.032 is installed at
`/usr/local/bin/verilator` there. Full rules:
[Verilator hosts](../design/verilator-hosts.md).

The four first-party modules develop only in this repository. Their former
standalone repositories are archived; never send work or PRs there. Go import
paths and dated provenance may keep the old names.
