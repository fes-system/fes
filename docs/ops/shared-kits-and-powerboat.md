# Shared Kits and Powerboat

Policy root: [AGENTS.md](../../AGENTS.md). This is the only copy of these
rules. Decided by Deano, 10 Dec 2026.

Outside agent sessions have ignored these rules. Obey them.

Kits of the same type are equivalent. Any core is fine on any kit of that
type, whichever one is free.

- DE10-Nano: Kit A and Kit B.
- DE25-Nano: J8G (serial `TRWU8J8G`, kit id `de25-j8g`) and CBL (serial
  `TRWU8CBL`, kit id `de25-cbl`). CBL is a normal DE25 kit. It is not on
  recovery hold.

Never substitute across types. A DE10 pass does not satisfy DE25, or the
reverse. Each kit keeps its own claim ledger, locks, serial-bound identity
check, card-write guard and restore baseline. One job per kit at a time.

Both DE25 kits share one physical HDMI capture switch. CBL is the kit
normally routed to capture. J8G is captured only when the owner flips the
switch by hand on request. DE25 jobs that need video default to CBL. A J8G
video job waits for that switch. The capture node is
`/dev/v4l/by-id/fes-ms2109-hil`. Do not open the raw MS2109 device.

Bare-metal TamaGo (`platform/embedded/`) needs exact-head DE25 kit HIL, the
same as Linux. A flaky result is investigated and rerun, not waived. QEMU,
host tests and DE25-Nano cross-builds stay the CI lane. SD boot trials need
no separate human approval beyond the kit claim. Flash, JTAG and QSPI writes
still need the owner's direct message as approval (`source` =
`direct-user-message` on that exact plan). The current uploader is still
CBL-specific; giving it a kit argument is a follow-up.

1. MUST claim the kit before you touch it, and log the result when you
   finish. There is no separate Powerboat host claim. Record owner, PR,
   and start time in that kit's Powerboat status file:
   `~/kit-status/kitA-STATUS.md`, `kitB-STATUS.md`,
   `de25-TRWU8J8G-STATUS.md` (J8G), or `de25-TRWU8CBL-STATUS.md` (CBL).
   That log is the single source of truth. NEVER take a kit that is leased
   or claimed by someone else. NEVER use a Slack reservation, and NEVER
   require a person to be present.
2. Pick any free kit of the required type. Restore that kit's own baseline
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

Firmware, ROMs, media and software may be placed on either kit of the right type. Use the
applicable kit lease and supported install, activation or media-delivery path;
these rules do not require keeping those artifacts on a host or Powerboat.

GPU jobs follow the [Shared GPUs](shared-gpus.md) section.

The four first-party modules develop only in this repository. Their former
standalone repositories are archived; never send work or PRs there. Go import
paths and dated provenance may keep the old names.
