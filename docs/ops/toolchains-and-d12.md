# Toolchains, Shared RTL under D12, Ops, and Machines

Policy root: [AGENTS.md](../../AGENTS.md).

### Toolchains
- Quartus is primary for DE25, pc386, PC/XT and the DE10 ZX81 family (ZX81, ZX80, TS1000, TS1500). nextpnr is advisory for those.
- Use Quartus wherever nextpnr timing closure is hard (Deano, 15 November 2026). An advisory nextpnr table for such a core lives in `config/advisory-pnr-recipes.toml`.
- DE25 is Quartus-only and needs Quartus Pro (Agilex 5). Both Powerboat and the 3090 box (fes-build-3090) have Quartus Pro 26.3 and can build DE25. Quartus Pro may run on either (Deano, 21 Nov 2026, replacing the 31 Oct "never run Quartus Pro locally on Powerboat"); `quartus_jobs.py pick` chooses by free slots and memory.
- Cyclone V is the primary platform and builds with Quartus Lite on Powerboat or chip-30x0-ai-dev (same install and `quartus_sh` digest).
- Every Quartus run holds the Quartus lease: one slot of the build host's pool for its edition, sized to that host's RAM ([design](../../docs/design/quartus-hosts.md)). The pool is read from `$FES_QUARTUS_POOL_FILE`, else `~/.config/fes/quartus-pool.toml`, else `/etc/fes/quartus-pool.toml`; the in-repo table is only the fallback. A host in none of those is refused (`FES_QUARTUS_ALLOW_UNLISTED=1` is the one-off opt-in for a machine that is not a build host). `locate_quartus` in `sources/misteross/scripts/quartus_tools.py` takes it, so producers and fit scripts hold it without asking; a runner with several seeds takes `quartus_lease(edition)` once per seed so others can interleave. An audit hook refuses a licensed `quartus_*` program from a process that holds no lease. For a shell script or a manual `quartus_sh`, run it under `python3 scripts/quartus_jobs.py run --edition lite|pro -- …` from `sources/misteross`. Never wrap a job in a private lock, never unlink a slot file, and keep Lander's `/tmp/lander-quartus-*.lock` files: each is the last slot of its host's pool. `tests/test_quartus_lease.py` fails on an unleased Quartus invocation.
- To use whichever build host has a free slot, run `python3 scripts/quartus_jobs.py remote --edition lite|pro -- COMMAND` from a pushed commit: on the host `pick` chooses, it checks that commit out clean into a new run directory under `/data/projects/fes-quartus`, runs COMMAND there under the lease, and replaces `{run}` in COMMAND with that run directory and `{cache}` with the host's toolchain cache. When both local hosts are full and `~/.config/fes/gcp-burst.toml` is configured, `quartus_jobs.py remote` automatically wakes and spills onto `fes-gcp-burst` (use `--no-burst` to stay local-only). Quartus output never goes to `/tmp` (Powerboat's `/tmp` is a shared 32 GB tmpfs).
- For multi-target or full-tier Verilator simulations (`pcxt`, `pc386`, `coleco`, etc.) when local hosts are busy or running Quartus fits, run `python3 scripts/sim_jobs.py remote --core <family>` (or `-- <make-targets>`) from a pushed commit; it prefers idle local hosts first and spills to `fes-gcp-burst` automatically.


### Shared RTL under D12

- **Merge to main.** For a change to RTL compiled by multiple machines or board variants, identify every affected core, board and product lane from the transitive compiled inputs, including generated RTL and includes. If coverage is uncertain, widen it to all possible consumers. On the reviewed head, pass the shared-block and affected consumer simulations and synthesis for each affected product configuration. Record the head, cells, commands and results on the PR. Mark physical qualification pending nightly only after the protected main nightly qualification has produced a first baseline; until then, shared-RTL PRs need normal pre-merge exact-head kit HIL like any other RTL change. These checks admit the source change to main. Core-specific RTL, producer, firmware, runtime and release-selection edits in a mixed PR still owe their own applicable merge checks.
- **Nightly qualification.** Freeze one main SHA and compare each cell with its last qualified selection. Include pending cells from failed or missed nights. Run the combined simulations and synthesis, then route and seal each affected final cell once per candidate using its normal product recipe, including required seeds, timing gates and applicable exact-artifact HIL. Preserve each board's kit, restore and evidence requirements. Record the contributing changes, source SHA, package and companion digests and results. Only promote cells that pass; promote dependent artifacts as a compatible set. A failure stays pending under Lander. Failed cells stay on the last qualified build. A nightly failure is never a reason to revert a merged PR.
- **OS and Tenfoot releases.** Select the last compatible qualified cores and board-specific MENU by immutable identity and record the selection in release evidence. Verify the selected board, runtime/driver capabilities, declared interfaces and required companions against the release. If a required cell has no compatible qualified selection, hold that release until one qualifies. Continue the release's own software, image and applicable hardware checks. A nightly pass qualifies the exact combined artifacts.


### Ops
- Check disk before launching a job. Refuse under 30G free.
- Every job needs a heartbeat and a Quartus time cap, and notifies on finish or fail.
- When stuck or looping, change approach and say what changed.


### Machines
- Powerboat does HIL, the kits and capture. DE25 capture is `/dev/v4l/by-id/fes-ms2109-hil`; never open the raw MS2109 device.
- The 3090 box (chip-30x0-ai-dev, also called fes-build-3090) is the second Quartus/CI builder, with Quartus Pro 26.3, and builds DE25 alongside Powerboat. It has 16 cores and 23 GB, so its Quartus pool holds one Pro job, or one Lite job beside it.
- Powerboat has Quartus Pro 26.3 (DE25/Agilex 5) and Quartus Lite (Cyclone V, the primary platform).
- `fes-gcp-burst` (optional on-demand GCE `c3d-standard-16`, 16 cores / 62 GiB usable RAM, 2 Pro + 3 Lite slots, Frankfurt `europe-west3-a`) is the cloud overflow builder for Quartus compiles (`quartus_jobs.py remote`) and Verilator simulations (`scripts/sim_jobs.py remote`). It wakes only when local hosts are busy and powers itself off after ~15 minutes idle ([setup guide](../../docs/gcp-burst-host.md)).
