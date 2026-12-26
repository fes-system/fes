# TamaGo Target HTTP & Discovery Integration (`agentapi/`)

Hosts `agentapi.Service`, wiring [FogCast targethttp](../../../../sources/FogCast/targethttp/README.md) (`github.com/fes-system/fes/sources/software/targethttp`), `network.HTTPServer`, [mdns.Responder](../mdns/README.md) (`_fogcast._tcp`), durable FAT32 core package storage (`FATPackageStore` over `FES/COREPKGS/`), serialized launch coordination (`PackageLauncher`), optional A/B OTA HTTP routes (`/v1/ota*` backed by [ota.Manager](../ota/README.md)), and live driver telemetry in `GET /v1/diagnostics` (`packages`, `block.Metrics`, `wdt.Supervisor`, `rtc.Clock`, `network.SNTPSyncer`, `gic.Controller`, and `adv7513.HDMIController`) over a live `board.Network` / `network.Link` interface.

`POST /v1/ota/stage` sends the raw OTA payload as the request body. Version,
target, expected SHA-256, and rollback epoch use the `X-OTA-Version`,
`X-OTA-Target`, `X-OTA-SHA256`, and `X-OTA-Rollback-Epoch` headers. When a
signature is required, send its bytes as standard padded Base64 in
`X-OTA-Signature`; the handler decodes and passes those bytes to
`ota.Manager.Stage` and its configured `VerifySignature` callback. The callback
decides whether an absent signature is acceptable.

## Core package storage & launcher

- `OpenFATPackageStore` implements `targethttp.PackageStore` over `*fat.Volume` or
  `*storagepolicy.Volume`, persisting canonical `<package_id>.fcore` archives and
  `SELECTIONS.JSON` under `FES/COREPKGS` with compare-and-swap selection updates
  and idempotent upload verification (`packages` stats reported in
  `GET /v1/diagnostics`).
- `NewPackageLauncher` implements `targethttp.Controller` and
  `targethttp.Launcher` over a `StateController`, `targethttp.PackageStore`, and
  explicit `Execute` / `Stop` hooks (QEMU `cmd/tenfoot` keeps `Launcher: nil`
  since physical FPGA activation is unavailable).
- QEMU `cmd/tenfoot` (`run.py tenfoot`) exercises `GET /v1/core-packages`,
  `POST /v1/core-packages`, CAS `PUT /v1/core-selections/{core_id}`, and reboot
  persistence end-to-end across two guest boots.

## DE25-Nano `cmd/fpgaload` integration (dormant on shipped SD profiles)

- `agentapi.ParseStartupFlags` and `agentapi.ReadBearerToken` (`FES/AGENT.TOK`)
  configure `cmd/fpgaload` (`agent_flags.go` / `agent.go`) from `--agent-*`
  builder flags (`--agent-ota`, `--agent-packages`, etc.) without embedding
  bearer tokens in ELF linker flags or `result.json`.
- When `StorageExpander` is configured, `GET /v1/storage/data-partition` and
  `POST /v1/storage/data-partition/expand` inspect and expand or create the
  `FESDATA3` ext4 partition under closed-bridge SD ownership.
- When `DevInput` is configured (`ReadOnly: false`), authenticated routes
  `GET /v1/development/input`, `POST /v1/development/input/keyboard`,
  `POST /v1/development/input/gamepad`, `POST /v1/development/input/mouse`, and
  `POST /v1/development/input/reset` inject virtual keyboard, gamepad, and
  mouse state alongside physical USB/Bluetooth devices.
- When `DisplayFrame` is configured (wired via `nativefabric.ProgramService.CaptureFrame`
  and `shell.FrameCapture` in `cmd/fpgaload`, and `NewMenuDisplayFrameController`
  in `cmd/tenfoot`), read-only Bearer-authenticated routes
  `GET /v1/display/frame?source=auto|raw|display&format=png|jpeg|raw&quality=N`
  and `GET /v1/display/stream?source=auto|raw|display&format=mjpeg|raw&fps=N&quality=N`
  serve raw (`FVC1`/`FV56`/`FVI1`, unscaled/uncomposited with tear-free
  trailer checks and static `last_frame` reuse), display (`960x720`/`1280x720`),
  or idle `MENU` frames with exact wire parity to Linux `mister-agent`
  (outside `isKitLeaseGuardedRoute` and `ReadOnly` gating, max 4 concurrent
  streams, per-frame `SetWriteDeadline(10s)`, capture-time monotonic `mono_ns`
  from `monoclock.NowNS()` for `FESF`).
- When `AudioStream` is configured (wired via `audiotap.Tap` in
  `nativefabric.ProgramService.CaptureAudio`, `cmd/fpgaload`, and
  `cmd/tenfoot`), read-only Bearer-authenticated
  `GET /v1/audio/stream?format=pcm|wav|raw|fesa` serves 48 kHz stereo `s16le`
  audio with exact wire parity to Linux `mister-agent` (independent 4-stream
  cap, outside `isKitLeaseGuardedRoute` and `ReadOnly` gating, per-chunk
  `SetWriteDeadline(10s)`). Priority is the shared HPS-window capture ring
  (`source="pcm2"` stereo or legacy `source="pcm1"` mono upmixed to stereo,
  detached synchronously before HPS window release), the DE25 PR-shell or
  MiSTer shell 1.10+ `0x4143` stereo audio capture FIFO (`source="fpga_fifo"`),
  and timed 20 ms silence (`source="silence"`). `FESA` carries `first_sequence`
  alongside `sequence` for discontinuity/gap reporting and shares the same
  SNTP-proof `monoclock.NowNS()` epoch as `FESF`.
- `build.py:agent_runtime_options` keeps every `--agent-*` opt-in dormant on the
  shipped byte-pinned `nano/sd-profile.json` and `nano/sd-dma-profile.json`
  (`network: null`; `tests/test_fesos_build_agent.py` pins all dormancy routes).

## Verification

```sh
GOWORK=off go -C sources/FogCast test -race -count=1 ./targethttp
GOWORK=off go -C platform/embedded/fesos test -race -count=1 ./agentapi
```

On a Linux machine with user and network namespaces, iproute2 and ethtool,
the following test starts the ordinary FogCast host with a stale target
address. It discovers the native responder over multicast, authenticates
the target and observes a change in lease ownership on a private Ethernet
link.

```sh
FES_TEST_NATIVE_MULTICAST=1 GOWORK=off go -C platform/embedded/fesos test \
  -race -count=1 ./agentapi -run '^TestHostDiscoversNativeTarget$'
```
