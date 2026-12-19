# Porting a MiSTer core to the DE25

A MiSTer port is a fork of a MiSTer core, built by the farm against the FES
DE25 MiSTer shell and published like any core
([ADR 0011](adr/0011-mister-ports-as-forks.md)). This page is the porter's
procedure. Forks are created only with Deano's word; nothing here creates one.

## The pieces

| Piece | Where | Owner |
| --- | --- | --- |
| Port metadata: core id, project, system, label, class, media, presentation, credits, declared interfaces, licence default and overrides | the fork's `fes/port.toml` | porter |
| Per-file licence record and SPDX expression | the fork's `fes/licenses.json`, written by the scan | porter (generated) |
| Pin: fork, commit on `fes`, board, release scope | [config/cores.toml](../config/cores.toml) | reviewed PR here |
| Generic DE25 producer | `sources/misteross/boards/de25nano/producers/build_mister_port_package.py` | FES |
| Licence scan and gate | `sources/misteross/scripts/port_licenses.py` | FES |
| Fork CI, weekly upstream sync, pin PR | reusable `.github/workflows/port-ci.yml`, `port-sync.yml`, `port-pin.yml`, called from the fork at tag `port-workflows-v4` | FES |

## Steps

1. **Licence check.** In a clone of upstream at the chosen commit, run
   `make port-init PORT_TREE=<clone> PORT_CORE_ID=mister.<name> PORT_UPSTREAM=<upstream URL>`
   (add `PORT_INIT_ARGS="--default-licence <SPDX>"` only when upstream has a
   root licence file that states it). It prints every compiled file the gate
   refuses. A port with refused files can be developed but never published;
   ask the author upstream to license them, or stop.
2. **Fork** (Deano's word first): into `fes-system` keeping the upstream name;
   create `fes` from the chosen commit, make it the default branch and protect
   it (no force-push); keep `master` as the pure upstream mirror; switch on
   Actions; add topics `mister-port` and `de25`.
3. **Scaffold.** `make port-init` on the `fes` checkout writes `fes/port.toml`
   (name and media extensions seeded from `CONF_STR`), `fes/licenses.json`,
   `fes/README.md` and the three workflow callers. Fill every `"todo"`, check
   the rest, rerun the scan (`python3 sources/misteross/scripts/port_licenses.py scan --tree <fork>`)
   and commit. The sync workflow needs the `FES_PORT_BOT_TOKEN` secret for port
   CI to run on its PRs; the pin workflow needs `FES_PIN_TOKEN`.
4. **Build** against the shell, fix what Quartus Pro on Agilex 5 refuses, mark
   every edit to an upstream file `FES:` with its reason, and pass the timing
   gate. `build_mister_port_package.py --check-only` runs the fetch, the licence
   gate, the shell's port check and the parse of the port's reviewed signoff
   table (`config/port-signoff/<core_id>.toml`) and, for a core that drives
   `SDRAM_*`, its SDRAM read table (`config/port-sdram/<core_id>.toml`: CAS
   latency, capture edge, controller clock; see the shell's README), as the
   farm does. Keep the upstream controller's CAS latency and edges wherever
   timing closes with them (CAS 2 does at 86 MHz on the DE25, narrowly, and
   not at 100 MHz; see [DE25 board SDRAM](de25-sdram.md)): the shell times the read from the table, with no extra clock.
   Fork CI runs
   the same port check on the tree
   (`sources/misteross/boards/de25nano/mister_shell/build.py check --port .`).
5. **Kit smoke** on any free DE25 kit with a freely redistributable test ROM.
6. **Register.** A PR adding the port's row to `config/cores.toml`
   (`release_scope = "held-back"` until it is ready to list). Main CI fetches
   the pin and reruns the gate. The next nightly builds, qualifies and
   publishes it to nightly; stable promotion needs Deano's OK as for every
   core.

Upstream merges arrive weekly as a PR from `master` into `fes`. Merge it with a
merge commit, never squash or rebase: pins name commits on `fes`, and the
merge base with `master` is the upstream commit the catalog names. A merged
`fes` opens the pin PR here.
