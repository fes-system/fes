# Toolchains, Shared RTL under D12, Ops, and Machines

Policy root: [AGENTS.md](../../AGENTS.md).

### Toolchains
- Quartus is primary for DE25, pc386, PC/XT and the DE10 ZX81 family (ZX81, ZX80, TS1000, TS1500). nextpnr is advisory for those.
- Use Quartus wherever nextpnr timing closure is hard (Deano, 15 November 2026). An advisory nextpnr table for such a core lives in `config/advisory-pnr-recipes.toml`.
- DE25 is Quartus-only and needs Quartus Pro (Agilex 5). Both Powerboat and the 3090 box (fes-build-3090) have Quartus Pro 26.3 and can build DE25. Quartus Pro may run on either (Deano, 21 Nov 2026, replacing the 31 Oct "never run Quartus Pro locally on Powerboat"); `quartus_jobs.py pick` chooses by free slots and memory.
- Cyclone V is the primary platform and builds with Quartus Lite on Powerboat or chip-30x0-ai-dev (same install and `quartus_sh` digest).
- Every Quartus run holds the Quartus lease: one slot of the build host's pool for its edition, sized to that host's RAM ([design](../../docs/design/quartus-hosts.md)). The pool is read from `$FES_QUARTUS_POOL_FILE`, else `~/.config/fes/quartus-pool.toml`, else `/etc/fes/quartus-pool.toml`; the in-repo table is only the fallback. A host in none of those is refused (`FES_QUARTUS_ALLOW_UNLISTED=1` is the one-off opt-in for a machine that is not a build host). `locate_quartus` in `sources/misteross/scripts/quartus_tools.py` takes it, so producers and fit scripts hold it without asking; a runner with several seeds takes `quartus_lease(edition)` once per seed so others can interleave. An audit hook refuses a licensed `quartus_*` program from a process that holds no lease. For a shell script or a manual `quartus_sh`, run it under `python3 scripts/quartus_jobs.py run --edition lite|pro -- …` from `sources/misteross`. Never wrap a job in a private lock, never unlink a slot file, and keep Lander's `/tmp/lander-quartus-*.lock` files: each is the last slot of its host's pool. Pro admission books the IP-generation peak until `quartus_ipgenerate` has finished and a later module is running, then the fit peak from the host file's `[pro]` table, so a second Pro compile can start while the first fits ([design](../../docs/design/quartus-hosts.md)). `tests/test_quartus_lease.py` fails on an unleased Quartus invocation.
- To use whichever build host has a free slot, run `python3 scripts/quartus_jobs.py remote --edition lite|pro -- COMMAND` from a pushed commit: on the host `pick` chooses, it checks that commit out clean into a new run directory under `/data/projects/fes-quartus`, runs COMMAND there under the lease, and replaces `{run}` in COMMAND with that run directory and `{cache}` with the host's toolchain cache. When both local hosts are full, `remote` waits. Pass `--burst` to wake and spill onto the paid `fes-gcp-burst` instead (needs `~/.config/fes/gcp-burst.toml`). Quartus output never goes to `/tmp` (Powerboat's `/tmp` is a shared 32 GB tmpfs).
- For multi-target or full-tier Verilator simulations (`pcxt`, `pc386`, `coleco`, etc.) when local hosts are busy or running Quartus fits, run `python3 scripts/sim_jobs.py remote --core <family>` (or `-- <make-targets>`) from a pushed commit; it uses the local hosts, and spills to the paid `fes-gcp-burst` only with `--burst`.


### Shared RTL under D12

Cores are applications on the FES OS (Deano, 2026-12-06). The rebuild triggers are in [When a core is rebuilt](../nightly-qualification.md#when-a-core-is-rebuilt).

- **Merge to main.** A change to RTL, generators or board infrastructure that several cores compile passes its shared-unit benches and the checks for any core it owns on the reviewed head. PR CI simulates the owning core plus the shared-unit benches. It owes no rebuild, netlist comparison, reseal or HIL for the other consumers: they keep their built packages, and the change reaches each of them at that core's next build. Core-specific RTL, producer, toolchain-lock, recipe, firmware and runtime edits in the same PR still owe their own merge checks.
- **Nightly.** Freeze one main SHA and run every core's full simulations, so a shared change that breaks a core is flagged the night after it lands. A failure files the nightly regression issue; it never withdraws a package or reverts a merged PR. Rebuild only the cells whose own inputs or declared interface majors moved, or that someone asked for, and give each rebuilt cell its normal recipe, seeds, timing and seal gates and applicable exact-artifact HIL. Promote only cells that pass; a failed cell stays on its last qualified package.
- **Interfaces.** Interfaces and ABIs are major.minor. A minor bump is compatible and rebuilds nothing. A major bump makes every core declaring the old major incompatible until it is rebuilt against the new one.
- **OS and Tenfoot releases.** Select the last compatible qualified cores and board-specific MENU by immutable identity and record the selection in release evidence. Verify the selected board, runtime/driver capabilities, declared interfaces and required companions against the release. If a required cell has no compatible qualified selection, hold that release until one qualifies. Continue the release's own software, image and applicable hardware checks.

### Ops
- Check disk before launching a job. Refuse under 30G free.
- Every job needs a heartbeat and a Quartus time cap, and notifies on finish or fail.
- When stuck or looping, change approach and say what changed.


### Machines
- Powerboat does HIL, the kits and capture. Both DE25 kits share one HDMI capture switch, normally routed to J8G. CBL has no usable HDMI capture. Moving capture to another capture-capable kit needs the owner to flip the switch and set `DE25_HDMI_SWITCH`. The capture node is `/dev/v4l/by-id/fes-ms2109-hil`; never open the raw capture device. Kit add, flash and re-image: [kit provisioning](kit-provisioning.md).
- The 3090 box (chip-30x0-ai-dev, also called fes-build-3090) is the second Quartus/CI builder, with Quartus Pro 26.3, and builds DE25 alongside Powerboat. It has 16 cores and 23 GB, so its Quartus pool holds one Pro job, or one Lite job beside it.
- Powerboat has Quartus Pro 26.3 (DE25/Agilex 5) and Quartus Lite (Cyclone V, the primary platform).
- `fes-gcp-burst` (optional on-demand GCE `c3d-standard-16`, 16 cores / 62 GiB usable RAM, 2 Pro + 3 Lite slots, Frankfurt `europe-west3-a`) is the cloud overflow builder for Quartus compiles (`quartus_jobs.py remote`) and Verilator simulations (`scripts/sim_jobs.py remote`). It is used only when asked for (`--burst` or `--host fes-gcp-burst`), wakes only when local hosts are busy, and powers itself off after ~15 minutes idle ([setup guide](../../docs/gcp-burst-host.md)).
