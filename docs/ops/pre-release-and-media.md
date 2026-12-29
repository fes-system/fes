# Pre-Release Development, Hardware, Media, and Releases

Policy root: [AGENTS.md](../../AGENTS.md).

## Pre-release development and review

FES has not made a release. Optimize routine work for a short edit/test/play
cycle. Use the affected checks and the changed artifact's hardware path;
do not run a full host/image/core campaign for every ready PR.

- The default OS image contains MENU display firmware and the locked idle
  RBF. Install playable cores independently through the catalog. A software
  or OS change does not require rebuilding or qualifying every playable core.
- Host changes use a private host. Kit agent/runtime/UI changes use
  `make kit-software` and the existing install/test/restore procedure on the
  running image. Core changes prepare and test the affected package, with no
  image build and no SD card ([Run a core on a kit](../run-a-core.md)).
- Docs, tests and CI tooling need no kit deployment. Image/boot changes
  still need a boot test; use `scripts/hil_plan.py` to identify deployed
  consumers rather than treating a build-tool edit as deployed software.
- Start with focused tests, then `make test-changed` and relevant parent
  checks. Full regression campaigns, exhaustive instrumentation and
  reproducibility checks belong to scheduled runs or explicit integration
  milestones. Do not repeat successful checks without a changed input,
  failure or unresolved concern. Reuse passing CI software evidence for the
  tested inputs; a kit smoke test does not require rerunning the full host
  suite on Powerboat.
- Review is still required to merge. A ready PR carries its changed artifact,
  completed checks and the specific remaining hardware check so Grokbot can
  run the appropriate path. Do not substitute an all-core build for that plan.

See [modular updates](../../docs/modular-updates.md#remaining-installer-separation)
and [the forward plan](../../docs/plans/forward-plan.md) for OS, software, core and
room installer separation.


## Hardware, media and releases

- Managed kits install immutable userspace bundles and queue activation at the next
  free lease boundary; see [kit software releases](../../docs/kit-software-releases.md).
  When the task installs a bundle, install that PR bundle on the kit's running
  image. A core-only run that does not change the bundle does not install one.
  Software goes before the image: before an image change, activate a bundle
  the new image accepts ([image compatibility](../../docs/kit-software-releases.md#image-compatibility)).
  After use, restore the designated baseline image and bundle named in the
  status file and log that restore. Activating the baseline bundle does not
  change the booted image. If the booted image is not the named baseline,
  first activate the baseline bundle if the running image accepts it, then
  restore that image and verify the boot; otherwise restore and verify the
  image, then activate the baseline bundle. Verify the active bundle before
  logging the kit restored.
  Bundle install-then-restore is pre-approved. A successful selection stays
  installed, and nothing restores a stock bundle automatically; the return to
  the baseline bundle is an explicit activation of the ID in the status file.
  Do not put another task's release in place of that baseline, require matching
  host commits, or put file overlays on a kit.
- A build never authorizes deployment. Kits of one type are interchangeable:
  DE10 kits A and B, and any DE25 kit in the live pool
  ([Shared kits and Powerboat](shared-kits-and-powerboat.md)). Claim one of
  the required type in its status file and hold the
  session described in [kit sharing](../../docs/kit-sharing.md). Never bypass
  another owner's lease with direct programming.
- Report which kind of evidence you have: host-only check, hardware diagnostic,
  or exact-artifact hardware acceptance. A new profile inherits no acceptance.
- `make media`, `make verify-media` and `make rollback-media` hold the media
  lease and never write a block device; see [bootable media](../../docs/bootable-media.md).
  Change `media/current` only through these leased commands. Writing a physical
  card needs an explicit device path plus the kit lease. An SD reburn of a
  designated test kit is pre-approved. Verify the device path is that kit's
  SD card before writing. End-to-end flash, re-image and update steps:
  [kit provisioning](kit-provisioning.md).
- Versioned appliance images follow [appliance releases](../../docs/appliance-releases.md):
  preserve factory, known-good, previous and loop-referenced images, and verify
  the booted image identity after reboot.
