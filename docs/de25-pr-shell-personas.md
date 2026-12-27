# DE25 HDMI PR-shell personas

Practical guide to the DE25 persistent HDMI+PR shell
(`de25-hdmi-pr-shell-v1`) and the CPU-HDMI capture path. The sealed
producer, bundle schema and dated kit notes are in
[hdmi_pr_shell/README.md](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md).
The three-tier video model is
[de25-video-tiers.md](design/de25-video-tiers.md). CPU capture-to-scanout
is [cpu-hdmi-capture-path.md](design/cpu-hdmi-capture-path.md).

## Personas that build today

`hdmi_pr_shell_personas.py` discovers persona modules from
`boards/de25nano/producers/hdmi_pr_personas/persona_*.py` and from each
family's `hdmi_pr_personas` list. The Spectrum's module lives in
[fes-spectrum](https://github.com/fes-system/fes-spectrum) at
`boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py`.

The default `--personas` list is `PERSONA_ORDER`:

| Persona | Hardware ID | Core ID | Revision |
| --- | --- | --- | --- |
| `idle` | `0xc0030001` | `fes.menu` | `persona_idle_b2` |
| `zx81` | `0xc0030002` | `fes.zx81` | `persona_zx81_b2` |
| `486sx` | `0xc0030003` | `fes.pc386` | `persona_486sx_b2` |
| `pong` | `0xc0030004` | `fes.pong` | `persona_pong_b2` |
| `spectrum` | `0xc0030006` | `fes.spectrum` | `persona_spectrum_b2` |
| `c64` | `0xc0030007` | `fes.c64` | `persona_c64_b2` |
| `pcxt` | `0xc0030008` | `fes.pcxt-dos` | `persona_pcxt_b2` |
| `atari_st` | `0xc0030009` | `fes.atari-st` | `persona_atari_st_b2` |
| `apple2` | `0xc003000a` | `fes.apple2` | `persona_apple2_b2` |
| `pc286` | `0xc003000b` | `fes.pc286` | `persona_pc286_b2` |
| `sg1000` | `0xc003000c` | `fes.sg1000` | `persona_sg1000_b2` |
| `coleco` | `0xc003000d` | `fes.coleco` | `persona_coleco_b2` |
| `sms` | `0xc003000e` | `fes.sms` | `persona_sms_b2` |

`0xc0030005` belonged to the removed RISC-V demo core. Released shell bundles
still carry it, so don't give the ID to another persona.

Firmware upload sizes the runtime prevalidates: 16 KiB (`spectrum`,
`apple2`), 36 KiB (`c64`), 73,728 bytes (`pcxt`), 192 KiB (`atari_st`).
Reviewed Logic Lock placement is `X2 Y5 X100 Y49`; routing is
`X1 Y4 X101 Y50`.

## Build, verify and pack

Quartus Prime Pro 26.3. Every Quartus run holds the Quartus lease.
For a pushed commit, dispatch with
`python3 scripts/quartus_jobs.py remote --edition pro --host auto --needs-vendor de25 -- ...`
from `sources/misteross`. Use `run` only for uncommitted bytes or a job that
must stay on this host. Nothing here programs a kit.

```sh
python3 sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_package.py \
  --vendor-archive /path/to/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --output out/de25-hdmi-pr-shell-work \
  --package-output out/de25-hdmi-pr-shell-sealed

python3 sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_package.py \
  --verify out/de25-hdmi-pr-shell-sealed

python3 sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_package.py \
  --pack out/de25-hdmi-pr-shell-sealed \
  --archive-output out/de25-hdmi-pr-shell.fhshell \
  --signing-key /path/to/ed25519-priv.pem

python3 sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_package.py \
  --verify-archive out/de25-hdmi-pr-shell.fhshell \
  --verify-key /path/to/ed25519-pub.pem \
  --require-signature
```

`--personas` defaults to the comma-separated `PERSONA_ORDER` above.
Bundle `manifest.json` `format` is `2`. Format 1 bundles must be rebuilt.
`control_build_id` is derived from the static shell alone.

## Build one persona against a released shell

A core repository does not need the other personas, the vendor archive or the
shell's IP generation to build its own persona.
`build_hdmi_pr_shell_release.py` and `build_hdmi_pr_persona_package.py`, both in
`boards/de25nano/producers/`, split the bundle build into three steps:

```sh
P=sources/misteross/boards/de25nano/producers

# fes, once per static shell: seal the shell with its idle persona only
python3 $P/build_hdmi_pr_shell_release.py --vendor-archive /path/to/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --work out/shell-release-work --output out/shell-release

# a family tree assembled by scripts/native_core.py: compile its persona alone
python3 $P/build_hdmi_pr_persona_package.py build --shell-release out/shell-release --persona spectrum \
  --work out/spectrum-work --package-output out/spectrum-persona

# no Quartus: put persona packages into the released bundle
python3 $P/build_hdmi_pr_persona_package.py compose --bundle out/shell-release/bundle --output out/composed \
  out/spectrum-persona [out/another-persona ...]
```

- Only the release step needs the vendor archive.
- A shell release holds the sealed idle-only bundle, the final static snapshot
  (`root_b2.qdb`), the base revision's assembler baselines and the generated
  project. It contains vendor IP, so keep it on our own build hosts.
- A persona package holds the persona's bitstream, its build record and its
  timing sign-off, and names the exact static shell it was compiled against.
  The build needs the Quartus version of the release, reuses the released root
  partition and applies the same timing, integrity and POF0 checks as the
  bundle build.
- `compose` refuses a persona compiled against another static shell, and a
  duplicate id or hardware id. The result is an ordinary format 2 bundle that
  `--verify`, `--pack` and the kits take unchanged. Its build record lists each
  composed persona's source commit in `dependencies` and its package id in the
  `persona_packages` parameter.
- A new static shell (a new `control_build_id`) needs a new release, and every
  persona built again against it.

## Persona switching

A switch freezes the PR region, loads the next persona bitstream, and
resumes. The static shell keeps HPS, scanout and I2S live across the
swap.

### Linux runtime

On a DE25 Linux kit the daemon commands are:

```sh
mister-runtime hdmi-pr-shell-status
mister-runtime hdmi-pr-shell-start [--bundle DIR] [--package-id SHA256]
mister-runtime hdmi-pr-shell-switch --persona ID [--firmware PATH] [--hps-window]
mister-runtime hdmi-pr-shell-stop-to-idle
mister-runtime hdmi-pr-shell-shutdown
```

FogCast host routes (bound to a target):

| Route | Effect |
| --- | --- |
| `GET`/`POST /api/v1/session/hdmi-pr-shell` | Status and `start` / `switch` / `stop_to_idle` / `shutdown` |
| `GET`/`POST /api/v1/session/hdmi-pr-shells` | List or install a `.fhshell` |
| `PUT /api/v1/session/hdmi-pr-shells/selection` | Select an installed bundle |
| `DELETE /api/v1/session/hdmi-pr-shells/{package_id}` | Remove a bundle (`409 HDMI_PR_SHELL_SELECTED` while selected) |

A `switch` body names `persona` and may name `firmware_path` and
`requires_hps_window`. `start` may name `bundle_path` or `package_id`.

For `pc286` (or `fes.pc286`), the switch may also bind a staged hard disk.
First stage the image on the target using the existing hard-disk image route.
Then include both `game_id` and `ata_disk` in the switch body. The disk object
contains its `sha256`, byte `size`, and `geometry` (`cylinders`, `heads`,
`sectors_per_track`, and optional `translation`). The host route also needs
`target`; the target route does not. The 286 is held while the paged disk
service is started and its geometry is committed. A switch or shutdown saves
the per-game disk changes and waits for accepted memory requests to drain
before the service and HPS window are released.
The saved record is on that kit; it is not automatically copied from a DE10.
Linux and FesOS use their existing separate disk-save stores, so changing
operating systems does not transfer a disk's changes automatically.
Omitting the disk starts the persona with no hard disk. These paths require
DE25 hardware qualification for the particular software and shell bundle used.

### FesOS

A Nano `fpgaload` build needs `--pr-shell`, or `--de25-parity-profile`
on a PIO SD profile (that profile sets `--pr-shell`). For PC286, FesOS reads
the saved or base boot sector while the guest is held and serves it to the
first matching disk request. Target routes:

| Route | Effect |
| --- | --- |
| `GET`/`POST /v1/session/hdmi-pr-shell` | Same actions as the host session route |
| `GET`/`POST /v1/hdmi-pr-shells` | List or install |
| `PUT /v1/hdmi-pr-shells/selection` | Select |
| `DELETE /v1/hdmi-pr-shells/{package_id}` | Remove |

FesOS build and boot are in [FesOS on DE25-Nano](fesos-guide.md).

The PC286 FesOS acceptance driver uses a claimed physical-HDMI kit to boot a
64/16/63 DOS image, write a unique file, stop and relaunch the persona, and
read back the saved disk after the kit is restored. Supply the FesOS image,
sealed shell, the runner's baseline core fixture, and a private DOS disk image;
the disk must have its FAT partition at LBA 63. Run it through the kit pool:

```sh
python3 scripts/powerboat/de25_pool.py --owner pc286-hil --needs-video yes --wait --run -- \
  python3 scripts/powerboat/verify_pc286_pr_shell.py --pr <PR> \
  --artifact <fesos.itb> --fcore <baseline.fcore> --shell <pc286.fhshell> \
  --disk <dos.img> --run-dir <empty-run-directory>
```

The driver records the frame source and session identity, requires a physical
HDMI capture of the guest's saved marker, and verifies the reconstructed disk.
The screen check tolerates small OCR errors; the disk readback requires the
exact marker bytes. Its pass applies only to the supplied artifacts and the
tested FesOS path. For a network-only diagnostic on a kit without physical
capture, use `--needs-video network` and pass `--network-only` to the driver;
that checks the displayed framebuffer but does not establish physical HDMI.

## Video path: CPU HDMI (Phase 3)

All 13 non-idle PR-shell personas emit raw capture frames for CPU-HDMI
(`capture: "pc386-native"` for `486sx`, `"de25-native"` for the other 12).
The static shell (`pr_base_b2`) connects `fes_de25_scanout_board` directly to
HDMI and keeps only the single-clock `clk_sys` `fes_hdmi_pr_audio_mux` latch.
The legacy pixel-domain video mux (`fes_hdmi_pr_video_mux`) and the
`pixel_clk`, `pixel_reset_n`, `machine_video`, and `video_active` PR slot
boundary ports have been removed from `pr_base_b2` and all 14 persona wrappers.

## Raw-capture field

Linux `libmister-runtime` and FesOS `prshell` both accept an optional
persona manifest field `capture`:

- omitted or `""`: no capture interface
- `"de25-native"`: advertise `fes.capture.de25-native` 1.0
- `"pc386-native"`: advertise `fes.capture.pc386-native` 1.0
- any other value is refused
- `idle` cannot declare capture

A capture persona needs an open HPS DDR window and the HPS DDR memory
capability. `pc386-native` also requires `fes.computer` 1.1 with
`fes.pc386.machine`.

The HDMI+PR producer writes `capture` for personas that declare it,
including PC286. Runtime and FesOS start CPU HDMI for those capture
personas. A persona without capture does not provide CPU-HDMI guest frames;
the idle persona displays the static shell.

## CPU-HDMI capture

`protocol.CpuHdmiCapable` is true when the active package declares
`fes.video.session-display` 1.0 and `fes.fabric.de25-scanout` 1.3, and
one of:

- `fes.computer` 1.0 or 1.1 with `fes.capture.pc386-native` 1.0 or
  `fes.capture.de25-native` 1.0, on `de25-linux-computer-v1` or
  `de25-hdmi-pr-shell-v1`
- a PR-shell `fes.application`, `fes.simple-computer` or
  `fes.simple-game` package with `fes.capture.de25-native` 1.0
- `fes.mister-shell` 1.3 or later with `fes.capture.de25-native` 1.0
  (`de25-mister-shell-v1`)

Control:

| Route | Where |
| --- | --- |
| `POST /v1/session/cpu-hdmi` | Target agent (Linux FogCast and FesOS) |
| `POST /api/v1/session/cpu-hdmi` | FogCast host API; FesOS in-process Tenfoot |

Actions are `status`, `start` and `stop`. Start-only fields include
`mode` (`beam`, `stripe`, `frame`), `scale`, `crt`, `stripes`, `cpu`,
`realtime` and `poll_us`. Tenfoot Screen FX defaults are CRT `none`,
scale `bilinear`, sync `beam`. Capture uses a 3 × 2 MiB slot window
with a trailer; native formats include `FVC1`, `FV56` and `FVI1`.

MiSTer ports on `fes.mister-shell` 1.3 already capture through that
path. See [Running MiSTer ports on DE25](mister-ports.md#running-mister-ports-on-de25).

## I2S audio

The static shell instantiates `fes_de25_machine_audio`. The persona
mux latches the slot's 16-bit sample; the audio block drives
`HDMI_MCLK`, `HDMI_SCLK`, `HDMI_LRCLK` and `HDMI_I2S`. The machine PLL
takes `CLOCK1_50` and supplies the audio clock. HDMI I2S acceptance on
FesOS `--pr-shell` is recorded in the
[hdmi_pr_shell README](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md)
(`#619`).
