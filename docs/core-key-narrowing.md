# Audited core-package source keys

The nine `native-integration-dev` FPGA producers use the committed
`sources/misteross/scripts/source_closures.json` manifest. Each entry lists the
files or directories that can affect that producer: its Python imports,
explicit HDL and constraint inputs, recipe, ABI definition, selected toolchain
lock, the toolchain recipe files hashed into the shared toolchain cache key
(`scripts/bootstrap.sh`, `lockfile.py`, `toolchain_cache.py`), core-local
sources, and only the shared RTL it uses. The functional record
retains the tracked files below those roots and the execution digest
(tool binaries, controlled environment and GPU inputs). New design-v1 records
separate design, toolchain and recording identity; the cache key excludes
audited packaging and toolchain inputs while preserving their full provenance.
The record also retains
`parameters.source_closure_mode = "audited-v1"`. Producers without a manifest
entry keep the original broad `scripts/` and owning-module roots and produce
byte-identical records.

A narrowed build enforces the declared roots. Python read opens and directory
listings and successful compiler opens and `getdents` listings under the
misteross source root must be covered. Generated `build/` outputs and temporary
files outside the source tree are exempt. A Python `open` of a directory or a
missing path is not a read: the audit event carries no `dir_fd`, so
`shutil.rmtree`'s descriptor-relative opens would otherwise resolve against the
working directory. A producer run as `python scripts/build_x.py` (`__main__`)
resolves to its `build_x` manifest entry, so the sidecar record it writes uses
the same roots as the canonical record FES derives by importing it. The existing executable-Markdown
policy and clean-source and historical-record validation still apply. An
uncovered read fails the build before package sealing; it never results in a
new cached package. A cached package is still checked against its immutable
manifest, payload, build record, original source revision and current
design key on selection. Toolchain drift is reported as an optional update;
`force` adopts the selected toolchain and requires its exact new build record.
Legacy combined-key entries remain in their original namespace and require a
one-time migration build. See the
[identity contract](../sources/misteross/docs/architecture/identity-and-lanes.md#functional-input-identity).

## Refresh a closure after a failure

The maintenance CLI lives in `scripts/closure_tools/` rather than beside the
producers because it loads producers by computed name. Producers only reach
the runtime half, `scripts/source_closure.py` (manifest loading), which has no
computed imports, so the HIL planner can still resolve every producer's
imports. A top-level script that imported `closure_tools` would be reported as
an unresolved import and force a full image.

On the Linux GPU builder, run the producer with an explicit read log. For
example, for Pong:

```sh
cd sources/misteross
python3 scripts/closure_tools/manifest.py record --producer build_fes_pong \
  --record /tmp/pong-reads.jsonl --record-only
python3 scripts/closure_tools/manifest.py derive --producer build_fes_pong \
  --record /tmp/pong-reads.jsonl
```

`--record-only` sets `FES_SOURCE_CLOSURE_RECORD_ONLY=1` and uses the broad key,
so a diagnostic artifact cannot populate the narrowed cache key. Normal
builds enforce the closure even when `FES_SOURCE_READ_RECORD` is set. Put the
printed roots into `source_closures.json`, inspect each new read, and run
`python3 scripts/closure_tools/manifest.py check`. `static --producer NAME` bootstraps
an import and pinned-input closure without a GPU. It can be too narrow; a
recorded build identifies omitted dynamic reads. `derive` collapses files to a
directory only if all tracked files below that directory were read or listed.
Simulation and testbench directories need investigation rather than automatic
inclusion.

## Observe broad video-part producers

The Coleco raster/native and Atari ST video-part producers still use their
original broad source roots. The separate observation driver runs their
unchanged entry points and records Python read attempts and directory
listings alongside the existing successful compiler trace events. It lives
outside the producer source roots, so the observer itself does not change a
video-part recipe key. For example, from a clean private FES worktree:

```sh
cd sources/misteross
python3 tools/audit_video_part_reads.py --producer coleco --root "$PWD" \
  --output /path/to/new/observation -- --shell /path/to/sealed-shell-output \
  --package /path/to/sealed-shell-package --variant direct --cache-root /path/to/cache
```

This runs a real part build, including the normal authenticated toolchain and
GPU lease. Use isolated build and artifact locations. Run direct and
scanlines for both Coleco profiles and for Atari ST (`--producer atari-st`).
`python-reads.jsonl` contains attempted operations, including failed opens;
`compiler-reads.jsonl` contains events from the existing compiler tracer.
Reads made by `source_input_closure` through `read_execution_data` carry the
`identity-enumeration` purpose; they remain in the log and must not be
automatically discarded as irrelevant to every future producer path.
`result.json` records the producer, arguments, source revision, script hash and
whether the entry point completed. It records package and shell paths, not
their immutable identities: retain and verify the selected package and shell
receipts separately before interpreting a profile's logs. The observer does
not see arbitrary native
syscalls, and Python's audit event does not expose `dir_fd` for relative
opens; aliases and unresolved paths therefore need separate investigation.
These observations are not exhaustive and do not justify narrowing roots by
themselves. A migration still needs fail-closed enforcement for each variant,
factory-inspector alignment, historical sealed-record tests, and the normal
qualification of any changed part.

## Nightly comparison

On a clean Powerboat checkout, run the parent comparison under the existing
FPGA lock. It resolves each narrowed package, then force-rebuilds the same
narrowed key with `FES_SOURCE_CLOSURE_AUDIT=1` in a separate snapshot and
private artifact cache. Audit mode keeps the narrowed roots, so the record and
the build ID every producer embeds in its bitstream are unchanged, but it
records reads instead of enforcing them. (A broad-key rebuild cannot be
compared: its record, and so its embedded build ID, always differs.) The check
fails if the functional key, the RBF/payload SHA256, the sealed ROM-map SHA256
(format 3) or the sealed manifest differs, or the rebuild reads outside the
narrowed roots. The manifest comparison drops `build.repository` and
`build.revision`, which the functional key also excludes: a narrowed package
reused from an earlier commit keeps that commit's provenance, so its manifest
SHA256 and package ID legitimately differ from the rebuild's. Both are still
recorded. The JSON report records keys, hashes, durations
and uncovered paths. A plan can be printed without a GPU:

Audit mode is only for that private rebuild. `scripts/recipes.py` refuses `FES_SOURCE_CLOSURE_AUDIT=1`, both when launching producers and when resolving or publishing a package, unless `FES_ARTIFACT_CACHE_ROOT` is a private cache that contains the `.fes-closure-audit-private-cache` marker the nightly creates. A normal build that inherits the variable fails fast instead of publishing an unenforced package to the shared cache.

```sh
python3 scripts/core_key_nightly.py --out /path/to/reports --dry-run
~/bin/fes-lock fpga -- nice -n 19 python3 scripts/core_key_nightly.py \
  --repo /path/to/clean/fes --out /path/to/reports
```

A sample **systemd user** timer (install and paths are operator choices):

```ini
# ~/.config/systemd/user/fes-core-key.service
[Unit]
Description=Compare narrowed FPGA core keys with full rebuilds
[Service]
Type=oneshot
ExecStart=%h/bin/fes-lock fpga -- /usr/bin/nice -n 19 /usr/bin/python3 /path/to/fes/scripts/core_key_nightly.py --repo /path/to/fes --out %h/fes-core-key-reports

# ~/.config/systemd/user/fes-core-key.timer
[Unit]
Description=Nightly FPGA core-key comparison
[Timer]
OnCalendar=*-*-* 02:00:00
Persistent=true
[Install]
WantedBy=timers.target
```

This changes cache selection only. Release and HIL evidence remains bound to
its exact artifact. Package selection continues to record `core_rbf_sha256`,
`payload_sha256`, and `functional_inputs_sha256`.
