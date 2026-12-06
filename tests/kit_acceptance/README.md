# C64 Lode Runner kit acceptance

Run with Python 3.11 or later, NumPy, Pillow and ffmpeg on Powerboat. Supply
the FogCast host and CLI binaries, the sealed DE10 C64 package being checked,
and the private original Brøderbund D64 and C64 firmware. Read the
[kit sharing procedure](../../docs/kit-sharing.md) and supply the named
baseline for the selected kit.

```sh
c64_args=(
  --kit A --config /path/to/fogcast/config.toml
  --kit-ssh /path/to/kit-ssh --software-status /path/to/software-status
  --api /path/to/fogcast-api --fogcast /path/to/fogcast --port 18727
  --package /path/to/c64.fcore --rom /path/to/c64-firmware.rom
  --disk /path/to/lode-runner.d64 --bundle "$BASELINE_BUNDLE" --image "$BASELINE_IMAGE"
)
python tests/kit_acceptance/lode_live.py "${c64_args[@]}" --out out/lode-kit
```

The routine command claims the kit and launches twice from disk. Each run
must show the attract HUD, a fresh Level 1 start, one life lost after Ctrl+A,
and a stable Level 2 redraw after Ctrl+U. Both frozen pre-advance controls
must withhold. A distinct flight ID and core generation identify each cold
launch. The runner verifies the exact package, media identities and kit
baseline and retains the receipts, including the final lane verdict.

An inconclusive milestone routes to two fresh launches with fixed input
timing, followed by 600 seconds of seeded play per launch. The sustained
lane also requires a visible score and a verified restart on each launch.
A failed control or uncertain identity or cleanup stops the run. Use
`--near-miss` for the live Ctrl+Q control or `--single` to capture one
milestone for diagnosis.

## Separate sustained coverage

Use the same command with `--sustained` to run the full lane directly. The
included systemd user units schedule it weekly at 06:00 on Sunday in Sofia
and write separate receipts. Copy the units from `systemd/` into
`~/.config/systemd/user/` on Powerboat and create
`~/.config/fes/lode-sustained.env` with these settings.

| Setting | Value |
|---|---|
| `FES_LODE_CHECKOUT` | Absolute production FES checkout |
| `FES_LODE_PYTHON` | Python executable with NumPy and Pillow |
| `FES_LODE_BASELINE` | Live HIL baseline manifest, typically `~/lander-hilq/current.json` expanded to an absolute path |
| `FES_LODE_KIT` | A or B |
| `FES_LODE_CONFIG` | FogCast config with the designated authenticated test target |
| `FES_LODE_KIT_SSH`, `FES_LODE_SOFTWARE_STATUS` | Existing helpers for that kit |
| `FES_LODE_API`, `FES_LODE_CLI`, `FES_LODE_PORT` | Host and CLI binaries and an available loopback port |
| `FES_LODE_PACKAGE`, `FES_LODE_ROM`, `FES_LODE_DISK` | The selected sealed archive and private firmware and disk |
| `FES_LODE_OUTPUT` | Existing private directory for run evidence |

Run `systemctl --user daemon-reload` and
`systemctl --user enable --now fes-lode-sustained.timer` after installing the
reviewed production checkout. The normal kit claim and baseline checks
apply to scheduled runs. A busy kit skips the scheduled attempt. The earlier full C64 campaign covers additional
cases and audio and video cadence. Its original input and evidence are
recorded in the [C64 acceptance report](../../docs/validation/2026-11-07-c64-game-acceptance/summary.md).
