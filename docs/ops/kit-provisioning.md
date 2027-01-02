# Kit provisioning, flashing, re-imaging and updating

Policy root: [AGENTS.md](../../AGENTS.md). Claim, restore and Powerboat
safety stay in [Shared kits and Powerboat](shared-kits-and-powerboat.md).
This page is the agent runbook for adding a kit, writing or replacing its
SD card, updating Linux or FesOS, promoting a HIL baseline, and rolling
back. Commands, paths and environment variables below were checked against
the current tree.

Nothing here is needed to run a core. A new or changed core is loaded over the
network on a kit that is already running:
[Run a core on a kit](../run-a-core.md).

Kits of the same type are equivalent. DE10-Nano kits A and B are
interchangeable. The DE25-Nano pool is the lab kits J8G and CBL, plus any
kits that joined by themselves. Capabilities and the live list are in
[Shared kits and Powerboat](shared-kits-and-powerboat.md). Never substitute
a DE10 kit for a DE25 kit, or the reverse. A DE10 pass does not satisfy a
DE25 check.

## Safety boundaries

- SD boot trials need no separate human approval beyond the kit claim.
- Flash, JTAG and QSPI writes need Deano's explicit OK as a direct user
  message (`source` = `direct-user-message` on that exact plan). Dual-boot
  SD cards keep the stock Linux HPS-first QSPI in place; switching OS does
  not reflash QSPI.
- [Shared kits and Powerboat](shared-kits-and-powerboat.md) also requires
  Deano's explicit OK for a reimage, an image or boot-config change,
  killing other people's processes, and closing PRs. An SD reburn of a
  designated test kit is listed there as pre-approved after the device
  path is verified as that kit's SD card. Never delete a factory or
  known-good rollback image.
- `make media`, `make verify-media`, `make rollback-media`,
  `make appliance-media` and `make verify-appliance-media` write regular
  files under `out/`. They never write a block device.
- A build or a successful media verification does not authorize a write
  to any device.

## Pre-flight and kit claiming

Work on Powerboat. Check disk (`>=30G` free). Read the kit ledgers in
`~/kit-status/` before touching hardware:

| Kit | Ledger |
| --- | --- |
| DE10 A | `~/kit-status/kitA-STATUS.md` |
| DE10 B | `~/kit-status/kitB-STATUS.md` |
| DE25 lab kit | `~/kit-status/de25-<SERIAL>-STATUS.md` |
| DE25 joined kit | `~/kit-status/joined-de25-<SERIAL>-STATUS.md` |

The last `## ` heading is the kit's state. `FREE` is available. `IN USE`
or `CLAIMED` is another job. `HELD` is a deliberate keep-out. `RESTORE_INCOMPLETE`
means a job changed the kit and could not prove the baseline is back.
Never take a kit that is leased, claimed, held, or restore-incomplete.
Never use a Slack reservation, and never require a person to be present.

### DE10 claim

Record owner, PR and start time in that kit's status file. Hold the kit
through restore. Keep Kit B's `u-boot.txt` line
`usb-storage.quirks=152d:0583:i`.

### DE25 claim

Every DE25 claim, including provisioning and image work, goes through
[`scripts/powerboat/de25_pool.py`](../../scripts/powerboat/de25_pool.py)
(Powerboat copy `~/lander-hilq/de25_pool.py`) with `--wait --run`. A
hand-rolled `flock` on the status locks, or a pool call without `--wait`,
jumps the FIFO queue.

Inspect the queue read-only:

```sh
~/lander-hilq/de25_pool.py --queue
```

Claim and run:

```sh
~/lander-hilq/de25_pool.py --owner <name> --needs-video no --joined-kits --wait --run -- <command>
```

Do not add `--kit` unless the test really needs that kit
([when it may](shared-kits-and-powerboat.md#let-the-queue-pick-the-kit)).

Before it claims a FREE kit, the pool reads `fogcast/dev-mode.json` from the
kit over SSH. If the person at the kit holds it, or has turned developer mode
off, the kit takes no new job and a waiting job stays in the queue. A kit
without that file, or one that does not answer, is claimed as before. While the
job runs, the kit's Home screen shows the `--owner` name.

It also passes over a kit whose Menu is not up (no
`/run/fogcast/software/launcher-ready.json`), whatever the status file says.
`--queue` lists such kits under `not_taking_jobs`. A job that repairs one names
it with `--kit` and passes `--menu-down-ok`; it goes before the jobs that wait
for that kit.

`--needs-video` values, from `de25_pool.py`:

| Value | Routing |
| --- | --- |
| omitted or `network` | Network frame capture. Any free DE25 kit; prefers a kit without HDMI capture. Exports `DE25_VIDEO_MODE=network`. |
| `yes` or `hdmi` | Physical HDMI capture. Goes to the capture kit and waits for it. |
| `no` | Non-video. Prefers a free kit without HDMI capture. |

Add `--needs-serial` for bare-metal FesOS or UART jobs that require a local
USB-serial console. For a lab kit the pool looks for
`/dev/serial/by-id/usb-TERASIC_DE25-Nano_<SERIAL>-if02-port0`. For a kit
that joined by itself it uses the verified `uart_dev` recorded in that
kit's restore baseline; `kit_join.py` binds that console automatically
when exactly one unbound local DE25 USB-serial device matches. The pool
checks device presence dynamically (override with
`DE25_SERIAL_BY_ID_DIR`, `DE25_SERIAL_KITS`, or `DE25_NO_SERIAL_KITS`) and
never dispatches `--needs-serial` jobs to kits whose USB-serial console is
missing on this host, including joined kits with no verified binding or
whose bound device is absent. A serial job that may use a joined kit also
passes `--joined-kits`, or names that kit with `--kit`. Check a joined kit's live serial capability as
[Shared kits and Powerboat](shared-kits-and-powerboat.md) describes.
Automated `hilq` adoption of the
`de25-fesos` lane also requires staging durable `projects/{computer-project,menu-project}`
and `inputs/ZX81.ROM` under `/home/deano/hil-assets/fesos-inputs` (or setting
`FESOS_INPUTS_DIR`).

Capture defaults to J8G (`TRWU8J8G`). CBL (`TRWU8CBL`) is automated-only
for HDMI: its HDMI capture is unusable (USB fault since 2026-12-15), so
CBL jobs use framebuffer capture, network frame capture and automated
tests, and they never open the capture device. `--kit <SHORT|SERIAL>`
refuses a physical HDMI job on a kit without capture, and still allows
`--needs-video network` and `--needs-video no`. Newly discovered kits
default to capture-capable unless listed in `DE25_NO_CAPTURE_KITS`.
`DE25_CAPTURE_KITS` is the highest-precedence allowlist. Record a moved
physical switch with `DE25_HDMI_SWITCH=<SHORT|SERIAL>`, or that token in
the `DE25_HDMI_SWITCH` file next to `de25_pool.py`. The capture node is
`/dev/v4l/by-id/fes-ms2109-hil`. Do not open the raw capture device.

`--wait --run` holds both ledger locks, writes the enclosing
`de25-pool-run` claim, and exports `DE25_POOL_HELD=1`, `DE25_SERIAL`,
`DE25_RESTORE_BASELINE` and `DE25_CLAIM_TOKEN`. Only that `--run` child
(`DE25_POOL_HELD=1`) writes its own ledger claim. Optional
`--wait-timeout` seconds returns exit 124; `0` waits indefinitely.

### Conditions of every DE25 job

While a job has the kit, the pool runs
[`hil_conditions.py`](../../scripts/powerboat/hil_conditions.py) beside it. It
samples, every five seconds, the kit's CPU, load, busiest processes and network
traffic, and each connection from Powerboat to the kit with the program that
owns it. So a skipped frame or lost sound block can be checked against what
else was using the kit, such as a live monitor page.

- The pool prints a one-line summary at the end of the job.
- `conditions.json` (means, peaks, connections) goes to the job's run directory
  when it names one with `DE25_RUN_DIR` or `--run-dir`.
- `~/fes-hil/conditions/<KIT>/<UTC time>/` has the same file and
  `samples.jsonl`, with a timestamp on every sample. The newest 60 per kit are
  kept.

It reads only, over one SSH session, and its trouble never changes a job's
result. A kit running FesOS, or one that is rebooting, gives no samples of its
own for that time; the connections from Powerboat are still recorded once the
kit has answered over SSH in that job. A stream opened straight from another
machine shows as a connection, without its rate.

Keep `hil_conditions.py` next to an installed copy of `de25_pool.py`; without
it, jobs run as before and nothing is recorded.

### Quiet mode for performance tests

Add `--quiet` when a job measures frame rate, sound or speed:

```sh
~/lander-hilq/de25_pool.py --owner <name> --needs-video network --joined-kits --quiet --wait --run -- <command>
```

While the job has the kit, the kit closes and refuses live monitor streams and
puts off its folder watch, its search for other kits and its update checks. The
monitor page says that it is paused, and for which job. Single frame captures
and HDMI capture keep working. The job sees `DE25_QUIET=1`, and the recorded
conditions say in how many samples the kit was quiet.

- **It ends with the job**, also after a crash or a lost connection: at the
  latest 90 seconds later, or at once when the kit restarts.
- **It needs kit software that knows it.** Older software keeps streaming. If
  the kit does not confirm the mode, the pool prints a warning and runs the job
  anyway. FesOS has no quiet mode.
- **It is the best case.** A feature that people use while something streams,
  such as network audio, also needs a normal run.

`--quiet` does not change who gets the kit: a held kit takes no job, quiet or
not. [`hil_quiet.py`](../../scripts/powerboat/hil_quiet.py) goes next to an
installed copy of `de25_pool.py`, like `hil_conditions.py`.

### HELD versus RESTORE_INCOMPLETE

Set and clear a keep-out only with
[`scripts/powerboat/kit_hold.py`](../../scripts/powerboat/kit_hold.py)
(Powerboat copy `~/lander-hilq/kit_hold.py`):

```sh
~/lander-hilq/kit_hold.py status
~/lander-hilq/kit_hold.py hold KIT --owner NAME --reason TEXT [--for 4h | --until ISO]
~/lander-hilq/kit_hold.py release KIT --owner NAME (--unchanged | --verified EVIDENCE)
```

`KIT` is `A`, `B`, `J8G` (also `D25`, `TRWU8J8G`), `CBL` (also
`TRWU8CBL`), or a kit that joined by itself, by its short name or serial.
Every scheduler treats `HELD` as not free. An expired hold
stays `HELD` and `status` flags it `EXPIRED`. Releasing someone else's
hold needs `--force`. `--unchanged` re-issues the previous `FREE` heading
and is refused if the kit was not `FREE` then. Otherwise verify the
baseline and pass the evidence with `--verified`. The tool refuses while
any of the kit's locks is held by a running job.

`RESTORE_INCOMPLETE` is written only by a runner or a recovery that found
that state. Never write `RESTORE_INCOMPLETE` as a hold or a keep-out
note; use `HELD`.

## Provision a brand-new kit

Build and verify the card image on the development host first. Then claim
the kit, write the card only after the safety checks above, boot, bind
identity, and register the kit in the pool. Do not reuse another kit's
address, SSH host key, `target_id` or baseline.

### Build the SD image

**DE10-Nano Linux appliance** ([bootable media](../bootable-media.md),
[appliance releases](../appliance-releases.md)):

```sh
make build
make verify
make media
make verify-media
```

`make media` publishes `out/native-integration-dev/media/current/fes.img`.
For a versioned appliance card:

```sh
make release RELEASE_VERSION=0.2.0-dev.1
make bootstrap RELEASE=/absolute/path/to/release-directory
make appliance-media RELEASE=/absolute/path/to/release-directory \
  BOOTSTRAP=/absolute/path/to/bootstrap-directory \
  OUTPUT=/absolute/path/to/new-card-directory
make verify-appliance-media RELEASE=/absolute/path/to/release-directory \
  BOOTSTRAP=/absolute/path/to/bootstrap-directory \
  OUTPUT=/absolute/path/to/new-card-directory
```

Prepare a separate FogCast `target_id` for each kit before assembling its
card ([bootable media](../bootable-media.md#preserve-the-kits-discovery-identity)).
`make media` reads `~/.config/fogcast/config.toml`, or
`FES_HOST_CONFIG=/absolute/path/config.toml`. `FES_UNPROVISIONED=1` or
`CI=true` skips automatic provisioning.

**DE25-Nano Linux** ([DE25 Linux](../de25-linux.md),
[appliance DE25 factory](../appliance-releases.md#de25-factory-selection)):

```sh
make release APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory RELEASE_VERSION=0.2.0-dev.1
make bootstrap APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory RELEASE=/absolute/release
make appliance-media APPLIANCE_BOARD=de25-nano \
  APPLIANCE_FACTORY=/absolute/managed-factory \
  APPLIANCE_VENDOR_BOOT=/absolute/prepared-vendor-boot \
  RELEASE=/absolute/release BOOTSTRAP=/absolute/bootstrap OUTPUT=/absolute/card
```

The managed DE25 card layout is `de25-nano-appliance-2g-v1`: 2 GiB FAT
plus a 32 MiB bootstrap. Fresh cards also need the leftover-capacity
`FESDATA3` partition before managed package installation or software
updates. Plan that expand against the retained card image:

```sh
python3 scripts/appliance_expand_dry_run.py plan --board de25-nano \
  --base-image /absolute/private/card.img --base-sha256 VERIFIED_CARD_SHA256 \
  --card-bytes CARD_BYTES
```

A physical FESDATA3 apply is limited to the DE25 reader
`/dev/disk/by-id/usb-Generic_STORAGE_DEVICE-0:0` and requires root plus
`WRITE_GO=1` ([appliance releases](../appliance-releases.md)). DE25
`appliance_expand_dry_run.py --board de25-nano` supports only
`plan` / `inspect` / `apply` / `verify` in `extra-partition` mode.

**DE25 FesOS launcher card** ([FesOS guide](../fesos-guide.md),
[launcher](../../platform/embedded/nano/launcher.md#3-build-and-verify-the-sd-image)).
```sh
export DE25_EMBEDDED_ARGS="--uboot-build /absolute/native-uboot \
  --entry-build /absolute/native-entry --native-build /absolute/native-sdk \
  --recovery-kit /absolute/recovery-kit --launcher-staging /absolute/new-launcher-staging"
make de25-embedded-image
make verify-de25-embedded-image
```

`make verify-de25-embedded-image` runs `launcher_image_verify.py`. Output defaults to
`out/de25-nano-embedded/` (`native-launcher-sd.img`).

**DE25 dual-boot card** ([DE25 dual-boot](../de25-dualboot.md)).

```sh
make de25-dualboot-image \
  DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --fesos-uboot-build /abs/tamago --fesos-staging /abs/staging"
make verify-de25-dualboot-image \
  DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --fesos-uboot-build /abs/tamago --fesos-staging /abs/staging"
```

The assembler default for `/FES/BOOT.CFG` is `--default-os linux`. Pass
`--default-os fesos` when the card should boot FesOS unless overridden.
Output defaults to `out/de25-nano-dualboot/` (`de25-nano-dualboot.img`).

### Write the card and boot

Positively identify that kit's SD device before any write. Never select a
device node by enumeration order. After the write, insert the card and
run an SD boot trial: cold boot, identify the kit, and confirm MENU or
Tenfoot is up. That trial needs no extra approval beyond the claim.

QSPI JIC packaging (`platform/embedded/nano/boot_flash_image.py`) and any
JTAG or flash programming stay behind Deano's explicit OK. Prefer the
Zero-QSPI dual-boot SD path, which leaves the stock Linux HPS-first QSPI
in place.

### Identity and network

- DE10: first boot runs `/etc/init.d/S15fes-ethaddr`. A readable SD CID
  yields `02:46:43:xx:xx:xx`. An existing FAT `linux/u-boot.txt`
  `ethaddr=` line is a manual override. Reflashing replaces the FAT, so
  re-add an override after reimaging when a specific address is required
  ([bootable media](../bootable-media.md#per-card-ethernet-mac)).
- DE25 Linux: `S38fes-network-id` preserves globally assigned MACs and
  replaces random locally administered vendor MACs with `02` plus 5 bytes
  of `SHA-256(sd_cid)` ([DE25 Linux](../de25-linux.md)). Dropbear
  generates per-board SSH host keys at first use. Serial console is
  `ttyS0` at 115200 baud.
- Keep the existing agent credential and the kit's FogCast `target_id`.
  Cloning one provisioned card onto two running kits makes discovery
  ambiguous.
- SSH starts only in developer mode, on DE10 and DE25 Linux. Before a pool kit
  first boots an image with that rule, and on every newly written card, put
  `{"enabled":true,"hold":false}` in `fogcast/dev-mode.json` on the FAT.
  Without it the kit is reachable only by serial console or its own screen
  ([developer mode](../kit-sharing.md#developer-mode-and-holding-a-kit)).
- Pin the SSH host key from that kit's own serial console before the
  first authenticated collect
  ([DE25 first-boot evidence](../de25-linux.md#first-boot-evidence-collection)).

### Register a DE25 kit in the pool

`de25_pool.py` discovers a lab board as soon as
`~/kit-status/de25-<SERIAL>-STATUS.md` exists, and a joined board from
`~/kit-status/joined-de25-<SERIAL>-STATUS.md`
(`DE25_KIT_STATUS_DIR`, default `/home/deano/kit-status`). Short name is
the last 3 characters of the serial; `kit_id` is `de25-<short>`. The live
pool is described in [Shared kits and Powerboat](shared-kits-and-powerboat.md).

A newly provisioned board is usable only after all of the following are
in place ([DE25 kit HIL](../de25-kit-hil.md#adding-de25-kits-to-the-pool)):

- ledger `~/kit-status/de25-<SERIAL>-STATUS.md` and its locks
- serial, MAC and SSH host key
- image and bundle identity
- retained card backup
- restore baseline
  `~/fes-hil/baselines/current-restore-de25-<SERIAL>.json`
  (`DE25_BASELINES_DIR`, default `/home/deano/fes-hil/baselines`)

J8G still accepts the legacy name `current-restore-de25.json` when the
serial-bound file is absent. Do not reuse another kit's baseline.

### Kits that join by themselves

A DE25 kit running Linux joins the pool when its person turns developer mode on
([developer mode](../kit-sharing.md#developer-mode-and-holding-a-kit)). Nobody
registers it. Powerboat runs
[`scripts/powerboat/kit_join.py`](../../scripts/powerboat/kit_join.py) every few
minutes. It finds the kits that announce themselves on the network, reads each
one over SSH, and writes the restore record, the status file and
`~/lander-hilq/kits/joined/<SHORT>`, which holds the kit's address.

- **Name:** the kit cannot read its board's USB serial number, so it gets
  `NET` and the last six hex digits of its MAC. `02:63:08:25:44:61` becomes
  `NET254461`, short name `461`. More can join or leave at any time; take
  the live list from `de25_pool.py` (no arguments or `--queue`), the files
  in Powerboat `~/kit-status/`, `kit_hold.py status`, or
  [Shared kits and Powerboat](shared-kits-and-powerboat.md).
- **Jobs:** a joined kit has no HDMI capture. It has a serial console only
  when its restore record names a verified `uart_dev` that exists on this
  host. It takes only jobs that pass `--joined-kits`, or name it with
  `--kit`. Pass the flag only for a job that reads the kit's identity from
  `DE25_SERIAL` and `DE25_RESTORE_BASELINE`, and never one that changes the
  image, the boot files or the flash: nobody has a backup of that card.
  A `--needs-serial` job may use a joined kit only when that verified
  console is present. An unnamed job also needs `--joined-kits`; naming
  the kit with `--kit` is enough for that one kit.
  The nightly tests do too, for every cell without HDMI, and use a joined kit
  before the capture kit. The pull request queue (`hilq.py`) does this by itself: joined kits and CBL
  take turns on network and no-video jobs, and J8G gets one only when no other
  kit can take it.
- **Hold:** the pool reads the hold before every job. A joined kit that does not
  answer, or whose address another board now has, takes no job.
- **Its record** is how its person left it. While the kit is free and idle, each
  pass brings it up to date, and the pool does the same just before a job gets the kit. After a failed restore the kit stays out until its
  image, software, kernel and mounts match the record again. To accept its present state instead,
  delete its `joined-de25-NET…-STATUS.md`; the next pass adds it again.
- **Its status file** has the `joined-` prefix so that older copies of
  `de25_pool.py`, which know nothing of joined kits, do not see the kit.

`kssh` on Powerboat must accept a plain IPv4 address as the kit name, and look up
a name it does not know in `kits/joined/`. Install `kit_join.py` next to
`de25_pool.py`, with a systemd user timer like `lander-hilq.timer` and a
`TimeoutStartSec`. `kit_join.py --list` shows the kits that answer.

Current tooling limits for a newly added serial:

- `kit_hold.py` accepts only `A`, `B`, `J8G`, `CBL` and kits that joined by themselves.
- `scripts/de25_serial_recovery.py --serial` accepts only `TRWU8J8G`.
- Recover a DE25 kit on that kit's own serial console when the pool reports
  one. A joined kit without a verified local USB-serial binding has no
  serial console. Do not recover one DE25 kit through another kit's ports.

If the new board has no usable HDMI capture, add its serial or short name
to `DE25_NO_CAPTURE_KITS` so physical HDMI jobs stay on a capture-capable
kit. Non-video and `--needs-video network` jobs can still use it.

## Re-image and update an existing kit

Claim the kit first. Software goes before the image: install and activate
a bundle the new image accepts, then change the image
([kit software releases](../kit-software-releases.md#software-before-the-image)).
`fes-update` refuses an image whose menu interfaces the selected bundle
lacks.

### Kit software (Linux)

Build a bundle against the retained verified base image, then install and
activate it with the private FogCast host config
([kit software releases](../kit-software-releases.md)):

```sh
make kit-software \
  KIT_SOFTWARE_BASE=/absolute/path/linux.img \
  KIT_SOFTWARE_BASE_SHA256=REVIEWED_IMAGE_SHA256 \
  KIT_SOFTWARE_VERSION=kit-2026.10.16
```

DE25:

```sh
make kit-sdk BOARD=de25-nano DE25_IMAGE=/absolute/path/verified-de25-image
make kit-software \
  BOARD=de25-nano \
  DE25_IMAGE=/absolute/path/verified-de25-image \
  KIT_SOFTWARE_BASE=/absolute/path/managed-de25-rootfs.img \
  KIT_SOFTWARE_BASE_SHA256=REVIEWED_IMAGE_SHA256 \
  KIT_SOFTWARE_VERSION=de25-dev.1
```

From `sources/FogCast`:

```sh
go run ./cmd/fes-software --config /absolute/path/config.toml --action status
go run ./cmd/fes-software --config /absolute/path/config.toml --action install \
  --bundle /absolute/path/kit-software.tar
go run ./cmd/fes-software --config /absolute/path/config.toml --action activate \
  --candidate INSTALLED_BUNDLE_ID --requester agent-task
```

A core-only run that does not change the bundle does not install one.
After use, restore the baseline image and bundle named in the status
file. Bundle install-then-restore is pre-approved.

### DE25 test kits follow main

[`scripts/powerboat/de25_kit_update.py`](../../scripts/powerboat/de25_kit_update.py)
moves the DE25 test kits to the kit software of `main` once a day. It tests that
software on one kit first, then updates each kit in turn and moves its restore
record. All of it goes through the kit queue. It names a kit only for that kit's
own update, and its test never uses a kit that joined by itself. It never
changes an image, a boot file or the flash.

It works in `~/fes-hil/de25-kit-software` on Powerboat (`DE25_KIT_UPDATE_DIR`):

| Path | Content |
| --- | --- |
| `kits` | Short names of the kits to update, one per line. A kit that is not listed is left alone, also when it is in the pool. |
| `fes/` | Its own clone of this repository. |
| `test-core/` | A sealed DE25 package that the test runs: the `.fcore`, `core-build.result` (`DONE <fcore> <sha256> <slug>`) and `commit`, the full commit that the package names. |
| `releases/<commit>/` | Tested bundles. The restore records point here, so do not delete one by hand. The script deletes those that no record names. |
| `runs/` | Logs of the last 30 days, and older ones that a record, a status file or a release names. |

- A kit that is off its restore record in more than its software is not touched.
  A kit on which the new software does not start goes back to its recorded bundle.
- It puts the file `/media/fat/fogcast/pool-updates` on each kit it updates. Such
  a kit takes no update from its channel by itself, which would put it off its
  record. To let a kit follow its channel again, take it off `kits` and delete the
  file.
- A commit that fails its test is not tried again; the next day takes a newer
  one. To try it again, delete `failed-commit`.
- While updates fail, one GitHub issue is open. A pass that succeeds closes it.
- Replace the test core when the software no longer accepts its shell version.
  Take one that a nightly has passed with network capture, such as the ZX81: the
  test may land on any registered DE25 kit, and only J8G has HDMI capture.

Install `de25_kit_update.py` in `~/lander-hilq` next to `de25_pool.py` and
`kit_join.py`, with the systemd user service `lander-de25-kit-update.service`
(`Type=oneshot`, `TimeoutStartSec=infinity`, `UMask=0077`,
`ExecStart=/usr/bin/python3 -u /home/deano/lander-hilq/de25_kit_update.py run`)
and a daily timer with `Persistent=true`.

### DE10 test kits get the MENU that the nightly waits for

A DE10 kit starts its MENU from its image. The nightly can therefore test a new
MENU package only on an image that holds it, and until then reports
`needs image` for `de10-nano/fes.menu`.
[`scripts/powerboat/de10_image_update.py`](../../scripts/powerboat/de10_image_update.py)
builds that image, installs it on the DE10 test kits and makes it their shared
baseline. **Turning it on needs Deano's OK**, because it updates images on kits
without asking each time.

One pass (`run`), meant for a daily timer on Powerboat:

1. It reads the nightly's record on `fes-build-3090`. It stops unless the nightly
   waits for a DE10 image, has waited for the same package for 12 hours
   (`--stable-hours`), and no nightly is running.
2. It builds the image from the commit of the kits' shared baseline, with that
   exact package. An image that needs another kernel or boot ABI is refused: that
   is a new card, not an image update.
3. It reads the finished image back: package, build commit, the interfaces that
   the kits' present software must provide, and a scan for secrets.
4. It claims all listed kits and the shared host together, once they are free, and
   checks each kit against the baseline. Then it updates one kit after another.
   Each must confirm the image, stay ready and pass the smoke test before the next
   one starts. If any step fails, every kit goes back to the old image. If all
   pass, `baseline.py sync-restore` moves the shared baseline.

`run --build-only` stops after step 3. `check` says what a pass would do and
changes nothing.

It works in `~/fes-hil/de10-image-update` on Powerboat (`DE10_IMAGE_UPDATE_DIR`):

| Path | Content |
| --- | --- |
| `kits` | The DE10 kits to update, `A` and `B`, one per line. While it is empty or missing, a pass builds the image and touches no kit. It must name every kit of the shared baseline, or nothing is installed. |
| `fes/` | Its own clone of this repository. |
| `releases/<package>-on-<image>/` | Checked images, for the image that the kits have now. |
| `runs/` | Logs of the last 30 days, and older ones that a record or a status file names. |
| `wanted.json` | The package that the nightly waits for, and since when. |
| `failed-package` | The package that failed on a kit. It is not tried again. To try it again, delete this file. |

- An update may delete a kit's previous image from the card. Before that, the
  script makes sure that `~/fes-hil/baselines/image-<sha8>` holds a checked copy.
  It deletes only copies that it made itself, after 30 days, and only when no
  baseline record, status file or release names them.
- A kit that is not back on the old image after a failure gets
  `RESTORE_INCOMPLETE` in its status file and stays out of the pool.
- While passes fail, one GitHub issue is open. The next pass that succeeds, or has
  nothing to do, closes it.
- A build needs 30 GB of free disk space and uses about 10 GB for a while.

It uses programs that exist only on Powerboat, in `~/lander-hilq`: `baseline.py`,
`hil_preflight.py`, `hilsmoke.py`, `kits/snap.sh` and `kits/kssh`. The kits' client
programs come from the build that `current.json` names. It holds the lock of
`promote-baseline.sh` while it updates kits, so the two never run together.

To turn it on, after Deano's OK:

1. Clone this repository to `~/fes-hil/de10-image-update/fes`.
2. Install `de10_image_update.py` in `~/lander-hilq` next to `kit_hold.py`.
3. Add the systemd user service `lander-de10-image-update.service`
   (`Type=oneshot`, `TimeoutStartSec=infinity`, `UMask=0022`,
   `ExecStart=/usr/bin/python3 -u /home/deano/lander-hilq/de10_image_update.py run`),
   with the `FES_CACHE_ROOT`, `FES_TOOLCHAIN_CACHE_ROOT` and
   `FES_TARGET_IMAGE_SHARED_CACHE` of the baseline builds as `Environment=`, and a
   daily timer with `Persistent=true`.
4. Read `check`, then `run --build-only`. Then write `A` and `B` to `kits`.

To turn it off, empty `kits`: from the next pass on, no kit is touched. Stop the
timer to end the builds too. Do not stop the service while it updates a kit.

### Linux image update and rollback

Use the FogCast operator client
([appliance releases](../appliance-releases.md#update-and-recover)):

```sh
make -C /absolute/path/to/FogCast build-fes-update
/absolute/path/to/FogCast/bin/fes-update --config /absolute/path/config.toml --action status
/absolute/path/to/FogCast/bin/fes-update --config /absolute/path/config.toml \
  --board de25-nano --action update --release /absolute/path/to/release-directory
/absolute/path/to/FogCast/bin/fes-update --config /absolute/path/config.toml \
  --board de25-nano --action rollback
```

`--board` defaults to `de10-nano`. A DE25 update also requires
`--board de25-nano`. The client acquires the kit lease. Keep it running
through trial confirmation. An unconfirmed trial returns to the verified
known-good image; if that image fails, the bootstrap tries the previous
release, then factory. Updates never replace bootstrap, kernel, U-Boot,
credentials or saves, and they do not rewrite `u-boot.txt`.

`scripts/powerboat/de25-image-gate.py` is the DE25 board-tier update,
rollback and watchdog gate. It changes the image and boot selection, so
every run needs Deano's explicit OK.

### FesOS image update and dual-boot slots

On a dual-boot card the live FesOS FIT is `/FES/UPLOAD.BIN`. A trial
keeps the previous FIT as `/FES/UPLOAD.BAK` and records
`/FES/TRIAL.CFG`. An unconfirmed or corrupt trial rolls back to
`UPLOAD.BAK`. Missing or invalid FesOS FITs fall back to
`/FES/LINUX.ITB`. `/FES/BOOT.CFG` holds `default=linux|fesos` and an
optional one-shot `next=` (`linux` or `fesos`). HTTP
`POST /v1/boot/os` accepts `target` `linux` or `fesos`.

Hot-deploy a dual-boot FIT over HTTP with
[`platform/embedded/fesos/deploy.py`](../../platform/embedded/fesos/deploy.py):

```sh
python3 platform/embedded/fesos/deploy.py \
  --target http://BOARD:8182 --token-file /absolute/private/token \
  --artifact /absolute/path/u-boot.itb --wait-ready
```

`--build` builds the FIT first. `--no-reboot` stages
`FES/UPLOAD.BIN` without rebooting. Channel updates use the same upload
path (`platform/embedded/fesos/osimage`).

Switch OS without touching QSPI ([DE25 dual-boot](../de25-dualboot.md#switching-oses)):

```sh
fes-os-select status
fes-os-select select fesos --reboot
fes-os-select select fesos --persist --reboot
```

From FesOS, UART `Ctrl-B` writes `next=linux` and reboots. HTTP
`GET`/`POST /v1/boot/os` selects `linux` or `fesos`. During the
2-second UART1 selector window, `l` boots Linux and `f` boots FesOS.

### Boot smoke

After an image or FIT change, verify the booted identity before any
baseline promotion or kit release:

- Linux: agent ready, runtime idle, lease free, managed image and active
  bundle match the expected hashes, MENU restored
  ([DE25 kit HIL](../de25-kit-hil.md#restore-baseline)).
- FesOS: exact-head DE25 kit HIL on the claimed kit. A flaky result is
  investigated and rerun, not waived. Dual-boot HTTP/UART smoke is
  [`scripts/powerboat/verify_fesos_2b.py`](../../scripts/powerboat/verify_fesos_2b.py).
- DE25 restore verifier:

```sh
python3 scripts/de25_restore.py \
  --baseline ~/fes-hil/baselines/current-restore-de25-<SERIAL>.json \
  --before /absolute/evidence/baseline-before.json \
  --after /absolute/evidence/baseline-after.json
```

A normal run accepts a boot-ID change when every other check matches and
reports `boot_id_changed`. Pass `--serial-recovery` only with a receipt
from a verified J8G serial SysRq reboot or the B1 image gate.

For a DE10 kit, restore exactly the baseline bundle and image named in
its status file. Log `FREE` only after the applicable restore checks
pass.

## Promote a baseline

Baselines are promoted only from main HIL passes. Let Powerboat
automation handle main updates. Do not run a manual promote after each
qualifying merge.

DE10 / shared host baseline ([AGENTS.md](../../AGENTS.md#kit-hil-baseline-tracking),
[kit sharing](../kit-sharing.md#baseline-promoter-source-and-adoption)):

- `lander-baseline-promote.timer` checks every 15 minutes.
- `lander-baseline-nightly.timer` is the 02:30 Europe/Sofia backstop.
- Both start `lander-baseline-promote.service`, which runs
  `baseline-auto.py`. The tracked source is
  [`scripts/hil/baseline-auto.py`](../../scripts/hil/baseline-auto.py).
  Merging that source does not install it.
- The poller compares the published `current.json` host commit to
  `origin/main` and passes that baseline as `--since` to
  `post-merge-promote.sh`.
- `promote-baseline.sh` and `rollback-baseline.sh` live in
  `~/lander-hilq` on Powerboat. They are not files in this repository.
- `promote-baseline.sh` builds from fetched main only, smokes available
  kits, logs busy kits as `BUSY`, publishes `current.json` only after
  smoke and activation succeed, and keeps the previous baseline.
- Promote only after the smoke passes and the rollback slot is intact.
  A failed candidate is latched and reported rather than retried
  automatically.

DE25 kits have no shared baseline. The daily update moves each listed kit's own
record ([DE25 test kits follow main](#de25-test-kits-follow-main)).

## Roll back

Linux appliance rollback on a claimed kit:

```sh
/absolute/path/to/FogCast/bin/fes-update --config /absolute/path/config.toml \
  --board de10-nano --action rollback
```

Use `--board de25-nano` on a DE25 Linux kit. Confirm the trial, then
verify the booted image and the baseline bundle.

FesOS rollback is the dual-boot selector restoring `FES/UPLOAD.BAK` when
a trial is unconfirmed, plus an explicit previous FIT if one was
retained. Keep Linux bootable on the same card.

Host / kit-software baseline rollback on Powerboat is
`~/lander-hilq/rollback-baseline.sh`. Automatic rollback uses it. It
restores the previous host, databases and software. There is no
`rollback-baseline.sh` in this repository.

Local published DE10 media selection, with no card write:

```sh
make rollback-media GENERATION='<previous-image-sha256>/<previous-evidence-sha256>'
```

If a DE25 network restore fails, keep the claim and both locks. J8G
serial recovery uses
`/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0` and
`scripts/de25_serial_recovery.py` ([DE25 kit HIL](../de25-kit-hil.md#j8g-serial-checked-recovery)).
A reimage or reflash during recovery still needs Deano's explicit OK.

## Related procedures

| Job | Read |
| --- | --- |
| Claim, restore, capture switch, Powerboat safety | [Shared kits and Powerboat](shared-kits-and-powerboat.md) |
| DE25 HIL, restore record, adding a serial | [DE25 kit HIL](../de25-kit-hil.md) |
| Development-session lease | [Kit sharing](../kit-sharing.md) |
| HIL classification | [HIL plan](../hil-plan.md) |
| DE10 flashable media | [Bootable media](../bootable-media.md) |
| Appliance update path | [Appliance releases](../appliance-releases.md) |
| FesOS build and kit rules | [FesOS on DE25-Nano](../fesos-guide.md) |
| Dual-boot slots | [DE25 dual-boot](../de25-dualboot.md) |
