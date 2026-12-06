# Working in FES

## Rules for all agents

Never rebase, force-push, or amend pushed commits on any PR branch or main. Update a PR branch by merging main into it. Don't push to a PR branch you weren't asked to work on.

All GPU work goes through the `gpu-run` wrapper. Never pin a GPU vendor. Every Quartus run holds the Quartus lease (`python3 scripts/quartus_jobs.py run --edition lite|pro -- ...` from `sources/misteross` for shell scripts/manual runs; see [Quartus hosts](docs/design/quartus-hosts.md)). The pool is the host file (`$FES_QUARTUS_POOL_FILE`, else `~/.config/fes/quartus-pool.toml`, else `/etc/fes/quartus-pool.toml`); the in-repo table is only the fallback, and an unlisted host is refused.

Nobody kills a GPU job, and nobody touches Deano's harness (~/harnesses on Powerboat) or its processes.

Never relax a seal or timing check; stop and report instead.

Delete superseded code instead of keeping compatibility shims or "kept for older kits" branches.

A core's locked nextpnr is only its last known good, not a required pin. If a newer nextpnr closes that core's timing, move the lock forward instead of changing RTL to fit the old version. Timing and seal checks still apply.

## PR scope

- One scope per PR. Don't bundle unrelated fixes.
- The PR body says `Closes #N` for the issue it resolves. Agents may open that issue themselves when opening the PR.
- Small, self-explanatory PRs may skip the issue and the `Closes #N` line.
- Before opening a PR, check for an open PR that already covers the change, and don't duplicate it.
- Stay inside the repo and the scope the task names.
- To be merged, complete a `@codex review` cycle until Codex reports okay (no major issues) or only nitpicky (P3) findings, then mark the PR ready (not draft) and put it in `lane:lander`.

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
2. Kits A and B are both designated DE10 test kits and are interchangeable.
   DE25 Linux board, package, runtime and image paths use Kit D25
   (`de25-j8g`, serial `TRWU8J8G`, Quartus Pro 26.3 only); never substitute a
   DE10 kit for DE25 HIL or vice versa. Bare-metal TamaGo work
   (`platform/embedded/`) cannot be tested on J8G yet: include `tamago` in
   the PR title, use host tests, QEMU and DE25-Nano cross-builds instead, and
   never touch `TRWU8CBL` unless explicitly assigned by Deano under its lease.
3. When a task installs a bundle, install that PR bundle on the kit's
   running image. A core-only run that does not change the bundle does not
   install one. Software goes before the image: before an image change,
   activate a bundle the new image accepts (`fes-update` refuses an image
   whose menu interfaces the selected bundle lacks). After use, restore the
   designated baseline image and bundle the status file names, and log that
   restore (for Kit D25, follow `docs/de25-kit-hil.md`). Activating the
   baseline bundle does not change the booted image.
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

GPU jobs follow the [Shared GPUs](AGENTS.md#shared-gpus) section.

nextpnr routing on HIP, CUDA, Metal and CPU gives bit-identical route outcomes. HIP,
CUDA and Metal timing and route evidence are interchangeable: references, pins, seed
results and replays from any of them remain valid on the others. This is route-result
equivalence only; production builds, promotion and seal evidence still require an
authenticated live HIP or CUDA backend as producer validators require, and they do
not accept Metal yet. Registered producers reject CPU-reference fallback
(`NEXTPNR_REQUIRE_GPU=1`), so CPU replays can inform experiments only. HIP, CUDA
and Metal builds share a design-v1 `BUILD_ID` when their design inputs match;
backend remains part of toolchain and recording identity. The front end that
elaborates the logic is the same kind of input: on a design-v1 record `front_end`
(`yosys`, `quartus-lite`, `quartus-pro`) and its program digest are toolchain
parameters, so which compiler elaborates a design does not move that design's
`BUILD_ID`, and a front-end change is advisory for an already sealed design
rather than a rebuild. The record's `device_family` parameter is the deliberate exception (distinct
from the `device_family` a toolchain lock entry carries, which rides in
`toolchain_pins`): it names what the design is compiled *for* rather than what compiled
it, so it is a design input and a Cyclone V build and an Agilex 5 build of one
source set do not share a design identity. Exact artifacts are
identified by package/payload hashes, and hardware acceptance follows those
exact bytes even though timing and route evidence is interchangeable. Historical combined identities are unchanged. Among current core
package producers, Apple II, Atari ST, C64, Coleco socket-v2, Menu, Pong,
RAM Tester, RISC-V, SG-1000, SMS and Spectrum accept `--gpu-router {HIP,CUDA}`.
The ZX81 family's registered producer is Quartus Lite and takes no GPU option;
its advisory nextpnr producer still accepts `--gpu-router`. The pc386 Quartus
sealer accepts it too, but only to select which toolchain slot it
authenticates; it routes nothing on a GPU. On a CUDA host, select CUDA and its
matching toolchain. `gpu-run` leases a device, not a backend;
record the backend in the build record. Never require a separate HIP run or
discount CUDA or Metal evidence. Never set `GPU_LEASE_IDS` per job (it is a box
inventory override).

Read [AGENTS.md](AGENTS.md) for every other working rule.
