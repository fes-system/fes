# DE25 Persistent HDMI+PR Shell (`de25-hdmi-pr-shell-v1`)

Promoted Stage B2 static shell and dynamic `slot_inst` persona wrappers for the
Terasic DE25-Nano (`A5EB013BB23BE4SCS`).

## Architecture & Boundary
- **Static base (`pr_base_b2`)**: Keeps HPS, 128-bit `fes_scanout` (720p60 continuous
  scanout + audio I2S), `fes_pr_control` (`0x10700`), `fes_pr_bridge` computer mailbox
  (`0x10300`, expanded to 64 B with generic audio capture FIFO at `0x10328`/`0x1032c`, magic `0x4143`) and 256 MiB SMMU DDR window control (`0x10400`), `fes_hdmi_pr_shell_bus`,
  and freeze-safe `clk_sys` `fes_hdmi_pr_audio_mux` resident across partial reconfiguration.
  `fes_de25_scanout_board` drives HDMI directly; the PR slot boundary is strictly single-clock
  (`100 MHz` `clk`) with stereo `audio_left[15:0]` / `audio_right[15:0]` outputs feeding
  `fes_hdmi_pr_audio_mux` and the `0x4143` capture FIFO, and no `pixel_clk`, `pixel_reset_n`, `machine_video`, or `video_active` ports.
- **Reviewed Logic Lock `slot_inst` region**: placement `X2 Y5 X100 Y49`, routing
  `X1 Y4 X101 Y50` (~83% of fabric).
- **Personas** (all 13 non-idle personas use raw capture + CPU-HDMI with manifest `capture` — `486sx` via `pc386-native`, the other 12 via `de25-native`; Phase 3 removed `fes_hdmi_pr_video_mux`, `persona_idle_b2.sdc`, `persona_486sx_b2.sdc`, and all `pixel_clk` / `machine_video` / `video_active` PR boundary ports):
  - `idle` (`0xc0030001`, `fes.menu`, `persona_idle_b2` / `hdmi_pr_realcore_slot_idle`; silent single-clock `clk` slot while static scanout drives HDMI, no `capture`)
  - `zx81` (`0xc0030002`, `fes.zx81`, `persona_zx81_b2` / `hdmi_pr_realcore_slot_zx81`; `capture: "de25-native"` via `fes_zx81_min_core` + `fes_de25_raw_capture_dyn` (`FVI1`) + `fes_de25_hps_window_capture`)
  - `486sx` (`0xc0030003`, `fes.pc386`, `persona_486sx_b2` / `hdmi_pr_realcore_slot_486sx`; `capture: "pc386-native"`, `suppress_presenter = 1'b1`, `pc386_vga_scanout` raw capture via `fes_de25_hps_window`)
  - `pong` (`0xc0030004`, `fes.pong`, `persona_pong_b2` / `hdmi_pr_realcore_slot_pong`; `capture: "de25-native"`, single-clock 100 MHz `fes_gp` `caps=0x000f` + `pong_game` + `320x240` scanner -> `fes_de25_raw_capture` (`FVI1`, `PALETTE_WORDS=1`) + `fes_de25_hps_window_capture`; `persona_pong_b2.sdc`, `fes_video_720p.v`, and `fes_gp_crossing.v` removed)
  - `riscv` (`0xc0030005`, `fes.riscv`, `persona_riscv_b2` / `hdmi_pr_realcore_slot_riscv`; `capture: "de25-native"`, single-clock 100 MHz `fes_application_gp` `.ENABLE_HPS_DDR(1)` `.ENABLE_SESSION_DISPLAY(1)` `caps=0x0903` + `160x120` framebuffer scanner -> `fes_de25_raw_capture` (`FVI1`, RGB332 `PALETTE_WORDS=64`) + `fes_de25_hps_window_capture`; `persona_riscv_b2.sdc`, `fes_video_720p.v`, and `fes_gp_crossing.v` removed)
  - `spectrum` (`0xc0030006`, `fes.spectrum`, `persona_spectrum_b2` / `hdmi_pr_realcore_slot_spectrum`, emitting `persona_spectrum_b2.slot0.rbf` -> `persona_spectrum.rbf`; `capture: "de25-native"` via `fes_de25_raw_capture` (`FVI1`, `320x240`) + `fes_de25_hps_window_capture`; `.ENABLE_SESSION_DISPLAY(1)` + `.ENABLE_HPS_DDR_WINDOW(1)`; requires an uploaded 16 KiB ROM via `fes.fabric.firmware-upload` `1.0` and provides a 128 KiB M20K dual-bank store for `fes.media.spectrum-tape` and `fes.media.spectrum-snapshot`)
  - `c64` (`0xc0030007`, `fes.c64`, `persona_c64_b2` / `hdmi_pr_realcore_slot_c64`, emitting `persona_c64_b2.slot0.rbf` -> `persona_c64.rbf`; `capture: "de25-native"` via `fes_de25_raw_capture` (`FVI1`, `384x272`) + `fes_de25_hps_window_capture`; `.ENABLE_SESSION_DISPLAY(1)` + `.ENABLE_HPS_DDR_WINDOW(1)`; requires an uploaded 36 KiB ROM via `fes.fabric.firmware-upload` `1.0` and provides a 174,848-byte M20K dual-bank store for `fes.media.c64-disk`)
  - `pcxt` (`0xc0030008`, `fes.pcxt-dos`, `persona_pcxt_b2` / `hdmi_pr_realcore_slot_pcxt`, emitting `persona_pcxt_b2.slot0.rbf` -> `persona_pcxt.rbf`; `capture: "de25-native"` via `fes_de25_raw_capture_dyn` (`FVI1`) + `fes_de25_hps_window_capture` sharing `win_*` with `pcxt_pr_window_memory` through `fes_pr_window_capture_arbiter` (reset from `reset_q`); `.ENABLE_SESSION_DISPLAY(1)` + `.ENABLE_HPS_DDR_WINDOW(1)`; requires an uploaded 73,728-byte BIOS+CGA/MDA font image via `fes.fabric.firmware-upload` `1.0`; legacy `pcxt_video_dynamic` and `pcxt_pr_video_dpram.v` removed)
  - `atari_st` (`0xc0030009`, `fes.atari-st`, `persona_atari_st_b2` / `hdmi_pr_realcore_slot_atari_st`, emitting `persona_atari_st_b2.slot0.rbf` -> `persona_atari_st.rbf`; `capture: "de25-native"` via `st_native_low_video` + `fes_st_med_high_capture` -> `fes_de25_raw_capture_dyn` (`FV56`) + `fes_de25_hps_window_capture` sharing `win_*` through `fes_pr_window_capture_arbiter` (reset from `reset_q`); requires an uploaded 192 KiB TOS/diagnostic ROM via `fes.fabric.firmware-upload` `1.0` and a 256 MiB HPS DDR SMMU window via `fes.memory.hps-ddr` backing 512 KiB ST RAM at `0x000000..0x07FFFF`, an 820 KiB writable `.st` floppy image at `0x080000..0x14CFFF` for `fes.media.atari-st-floppy`, and 192 KiB ROM at `0x180000..0x1AFFFF`; legacy `st_video_adapter` removed)
  - `apple2` (`0xc003000a`, `fes.apple2`, `persona_apple2_b2` / `hdmi_pr_realcore_slot_apple2`, emitting `persona_apple2_b2.slot0.rbf` -> `persona_apple2.rbf`; `capture: "de25-native"`, single-clock 100 MHz `apple2_pr_raw_capture` (`560x192` text/lo-res/mixed/hi-res NTSC) -> `fes_de25_raw_capture` (`FVI1`, `PALETTE_WORDS=4`) + `fes_de25_hps_window_capture`, `.ENABLE_SESSION_DISPLAY(1)` + `.ENABLE_HPS_DDR_WINDOW(1)`, `caps=0x301f`; requires an uploaded 16 KiB ROM via `fes.fabric.firmware-upload` `1.0` and provides a 143,360-byte M20K dual-bank Disk II store for `fes.media.apple2-disk`; `persona_apple2_b2.sdc` and `apple2_video.v` removed)
  - `pc286` (`0xc003000b`, `fes.pc286`, `persona_pc286_b2` / `hdmi_pr_realcore_slot_pc286`, emitting `persona_pc286_b2.slot0.rbf` -> `persona_pc286.rbf`; `capture: "de25-native"` via `pc386_vga` `NATIVE_CAPTURE=1` (`pc386_presenter` dropped) with experimental 286 protected mode and a built-in 96 KiB M20K VGA+AT BIOS ROM, 256 MiB HPS DDR SMMU window via `fes.memory.hps-ddr` / `fes.fabric.de25-hps-window`, and `fes.computer` `1.1` `caps=0x01013009` with `fes.media.ata-disk` / `fes.fabric.de25-ata-paged` and `fes.keyboard.events`)
  - `sg1000` (`0xc003000c`, `fes.sg1000`, `persona_sg1000_b2` / `hdmi_pr_realcore_slot_sg1000`, emitting `persona_sg1000_b2.slot0.rbf` -> `persona_sg1000.rbf`; `capture: "de25-native"`, runs `sg1000_machine` + `fes_application_gp` (`.ENABLE_HPS_DDR(1)` `.ENABLE_SESSION_DISPLAY(1)`) + `256x192` TMS9918 `pix_step` packer -> `fes_de25_raw_capture` (`FVI1`, `PALETTE_WORDS=4`) + `fes_de25_hps_window_capture` at 100 MHz with M20K RAM inference, declares `fes.application` `1.0` `caps=0x0936` with 16 KiB `fes.media.blob` cartridge upload and deferred `ExecutionRelease`; `coleco_video_720p.v` and `sg1000_application_gp.v` removed; `coleco_video_dpram.v` retained for `coleco_vdp` line buffers)
  - `coleco` (`0xc003000d`, `fes.coleco`, `persona_coleco_b2` / `hdmi_pr_realcore_slot_coleco`, emitting `persona_coleco_b2.slot0.rbf` -> `persona_coleco.rbf`; `capture: "de25-native"`, runs `coleco_machine` + `coleco_application_gp` (`.ENABLE_SESSION_DISPLAY(1)`) + `256x192` TMS9918 `pix_step` packer -> `fes_de25_raw_capture` (`FVI1`, `PALETTE_WORDS=4`) + `fes_de25_hps_window_capture` at 100 MHz with a built-in 8 KiB reset ROM (`coleco_reset_rom.hex`) and M20K RAM inference, declares `fes.application` `1.0` `caps=0x097e` with 32 KiB `fes.media.blob`/`fes.media.blob-stream` cartridge upload and deferred `ExecutionRelease`; `coleco_video_720p.v` removed; `coleco_video_dpram.v` retained for `coleco_vdp` line buffers)
  - `sms` (`0xc003000e`, `fes.sms`, `persona_sms_b2` / `hdmi_pr_realcore_slot_sms`, emitting `persona_sms_b2.slot0.rbf` -> `persona_sms.rbf`; `capture: "de25-native"`, runs `sms_machine` + `fes_computer_gp` + `256x192` RGB222 `pix_step` packer -> `fes_de25_raw_capture` (`FVI1`, `PALETTE_WORDS=16`) + `fes_de25_hps_window_capture` at 100 MHz with M20K RAM inference, declares `fes.simple-computer` `1.0` `caps=0x011f` with 32 KiB `fes.media.blob`/`fes.media.blob-stream` cartridge upload and deferred `ExecutionRelease`; `sms_video_720p.v` removed; `coleco_video_dpram.v` retained for VDP line buffers)

The PC286 persona resets its memory-port hold state and ATA endpoint when
the PR slot resets. Each launch starts with an empty drive so the host can
attach the base disk and its saved changes. Holding the CPU in reset during
a session preserves the attached disk.

*Note: the dated resource/timing sections below (5-, 6-, 7-, and 8-persona builds) are historical records prior to the Phase 2A raw-capture migration (`build_id=e046ff2a70b8ae6d37d846e5981305bd`, `control_build_id=d96bf595f9ac4dbbdd14a4f87d72dc66`, `15/15` pass, `0` negative STA rows, worst slack `+0.002 ns`).*

## Resource & Timing Summary (5-Persona Sealed Build `45f7c1b24f6a549a30c3e8213bf1e9a2`)
Sealed with Quartus Prime Pro `26.3.0 Build 114` (`100.00%` static `root_partition` reuse,
POF0 region `0x01000000`, `0/19` negative STA rows across all revisions):

| Revision | Persona ID | Core / ABI | `slot0` ALMs (`37,840` cap) | `slot0` M20Ks (`301` cap) | `slot0` DSPs (`135` cap) | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`6,176.6 / 8,960` static ALMs) | `347.5` | `1.0` | `0` | `+0.033 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` | `370.2` | `1.0` | `0` | `+0.033 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`fes.computer` `0x680f`) | `3,357.3` | `149.0` | `0` | `+0.033 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`fes.computer` `0x3109`, 256 MiB HPS window) | `33,373.9` | `167.0` | `22` | `+0.002 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`fes.simple-game` `0x000f`) | `797.5` | `0.0` | `0` | `+0.003 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`fes.application` `0x0003`) | `1,623.2` | `42.0` | `0` | `+0.001 ns` |

### 6-Persona Sealed Build (`06f7e30f0ebc3662629090c49203abbc`)
Adding `spectrum` (`0xc0030006`, `fes.spectrum`), sealed with Quartus Prime Pro `26.3.0 Build 114`
(`package_timing_admission: true`, `control_build_id=34203da18ff6895e5dca89c425275d4f`,
`root_qdb_sha256=11b512e3fd10b7ff8d87d2ad250576bc35ff92c1506497e37ba0441225597cbc`,
`pof0=0x01000000` / `e0466bb2af0f167f6a8106400e9fc816a2d4d0e0583d404d5bab266cfd8ea84e`,
`100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 7 revisions;
`shell.core.rbf` `1,351,680` bytes, `persona_spectrum.rbf` `1,081,344` bytes):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base | `19` | `0` | `0` | `+0.004 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` | `19` | `0` | `0` | `+0.004 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` | `19` | `0` | `1` | `+0.004 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (256 MiB HPS window) | `19` | `0` | `12` | `+0.000 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` | `19` | `0` | `1` | `+0.001 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` | `19` | `0` | `1` | `+0.004 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (16 KiB uploaded ROM, 128 KiB M20K store) | `19` | `0` | `1` | `+0.001 ns` |

### 7-Persona Sealed Build (`83962f2edf415c1df4ff4e7baef9022f`)
Adding `c64` (`0xc0030007`, `fes.c64`) and synchronous PR `slot_inst.reset` (`reset_q`) across `fes_pr_firmware_upload.v` / `fes_pr_computer_mailbox.v` (keeping static `fes_firmware_upload` and `fes_computer_mailbox_core` contracts and `gp_mailbox|exec_reset` hierarchy unchanged), sealed with Quartus Prime Pro `26.3.0 Build 114`
(`package_timing_admission: true`, `control_build_id=b234a5ab500f8a678cca10c705998fa7`,
`package_id=4217bb05bcd59491b3e58378124506cb8406ff89a293432af55c1fd6f69b8e4e`,
`root_qdb_sha256=6234e56efa132c09c532cf28d5028b8273ec618dfab296572a38b2babd49383e`,
`pof0=0x01000000` / `e79fe5419352dff8a09407cb3a7f1b0f35491088f3d458f646a4a588a9d43b3a`,
`100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 8 revisions;
`shell.core.rbf` `1,351,680` bytes, `persona_c64.rbf` `1,413,120` bytes,
`persona_c64_b2` total design `13,851 / 46,800` ALMs (30%), `268 / 358` M20Ks (75%), `5 / 188` DSPs (3%)):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,351,680` B) | `19` | `0` | `0` | `+0.001 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `700,416` B) | `19` | `0` | `0` | `+0.001 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,024,000` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,239,936` B, 256 MiB HPS window) | `19` | `0` | `12` | `+0.001 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `741,376` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `851,968` B) | `19` | `0` | `1` | `+0.000 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,081,344` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,413,120` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.001 ns` |

### PC/XT Compile Proof (`601671c98017cbaa4b9043e89c850f02`)
Adding `pcxt` (`0xc0030008`, `fes.pcxt-dos`), compile-only proof with Quartus Prime Pro `26.3.0 Build 114` (`--personas idle,pcxt`, `package_timing_admission: true`, `control_build_id=45748463ad74c953f537d4a1215ce510`, `root_qdb_sha256=07d42cac68e85e66873887d05f6cb179c7b99c9b5336e9e5ef8e8575dcad30f4`, `pof0=0x01000000` / `e393bda199c7b40e24f508b6e1a60e75c0ac18e0fc3b06e8e740a0a8f13be0f4`, `100.00%` static `root_partition` reuse, `0/19` negative STA rows across `pr_base_b2` / `persona_idle_b2` / `persona_pcxt_b2`, `shell.core.rbf` `1,355,776` bytes, `persona_pcxt_b2.slot0.rbf` `1,400,832` bytes, `integrity: OK`):
- `slot_inst` fit: `7,884.2 / 37,840 ALMs` (`20%`), `188 / 301 M20Ks` (`62%`), `0 / 135 DSPs` (`1` Critical Warning `19854` for PR RAM init values).
- STA slack (`persona_pcxt_b2`): Setup `100 MHz +2.971 ns` / `74.25 MHz +2.763 ns` / `HDMI_TX_CLK +0.998 ns`, Hold worst `0.000 ns`. Exact-head DE25 kit HIL remains pending.

### 8-Persona Sealed Build (`dd9365db5c331ef1cb7e9d9e8de45e9a`, pre-PC/XT merge)
Adding `atari_st` (`0xc0030009`, `fes.atari-st`) with its 100 MHz 5-client fair round-robin `atari_st_pr_window_memory` bridge (`st_system` + `st_video_adapter` `NATIVE_LOW_CAPTURE=0` + `fes_video_part_direct` + `fes_pr_firmware_upload` + `fes_pr_computer_mailbox`), sealed with Quartus Prime Pro `26.3.0 Build 114`
(`format: 2`, `package_timing_admission: true`, `control_build_id=4bd511a9b19723f0de0629f7d9cb5d56`,
`package_id=93277befe84db5322fda880e773fda8e012f1d27c3fa90166d9d958818bb0a9d`,
`root_qdb_sha256=f3a1726f0208c89124fcc8f70a0fe2a40bd9584e9158008b0db486e64ea6fc02`,
`pof0=0x01000000` / `f732a216e1d240a88ccfb0352dd803e3e0112443a588112b484179f0285c5e5a`,
`100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 9 revisions;
`shell.core.rbf` `1,355,776` bytes, `persona_atari_st.rbf` `1,384,448` bytes,
`persona_atari_st_b2` total design `14,170 / 46,800` ALMs (30%), `16,792` regs, `16 / 358` M20Ks (4%), `4 / 188` DSPs (2%)):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,355,776` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `716,800` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,044,480` B) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,346,432` B, 256 MiB HPS window) | `19` | `0` | `12` | `+0.002 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `757,760` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `868,352` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,101,824` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,425,408` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,384,448` B, 192 KiB ROM + HPS DDR window/floppy) | `19` | `0` | `2` | `+0.002 ns` |

### 9-Persona Sealed Build (`6595d5a69c6d9dd81cc0514073825f6c`)
Post-`main` merge combining `pcxt` (`0xc0030008`, `fes.pcxt-dos`, 73,728 B ROM + HPS DDR window) and `atari_st` (`0xc0030009`, `fes.atari-st`, 192 KiB ROM + HPS DDR window/floppy), sealed with Quartus Prime Pro `26.3.0 Build 114` (`format: 2`, `package_timing_admission: true`, `control_build_id=cfc3b51d3c4983decaadb2964b62e1fa`, `package_id=b9721560a4a75f956a31919d353b2be3ee94a1eac839855ab7091d1abd55fdd3`, `root_qdb_sha256=2a4f9c777cd5f350afebe06b259f8df8799b5eb1d3f714badc7f923249864d4e`, `pof0=0x01000000` / `0b5f681e0a24083be54f6efd128a548aa23c3fe1d41a368378fa9d55097ecf54`, `100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 10 revisions, `integrity: OK`; `persona_pcxt_b2` total design `14,447 / 46,800` ALMs (31%), `15,107` regs, `191 / 358` M20Ks (53%), `0 / 188` DSPs; `persona_atari_st_b2` total design `14,384 / 46,800` ALMs (31%), `16,757` regs, `16 / 358` M20Ks (4%), `4 / 188` DSPs (2%)):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,355,776` B) | `19` | `0` | `0` | `+0.003 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `712,704` B) | `19` | `0` | `0` | `+0.003 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,056,768` B) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,317,760` B, 256 MiB HPS window) | `19` | `0` | `12` | `+0.003 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `753,664` B) | `19` | `0` | `1` | `0.000 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `868,352` B) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,101,824` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,429,504` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `fes.pcxt-dos` (`persona_pcxt.rbf`, `1,409,024` B, 73,728 B ROM + HPS DDR window) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,388,544` B, 192 KiB ROM + HPS DDR window/floppy) | `19` | `0` | `2` | `+0.002 ns` |

### 10-Persona Sealed Build (`7361f73c772e7cdb2b6b28c01dc5b08d`)
Adds `apple2` (`0xc003000a`, `fes.apple2`, 16 KiB ROM + 143,360 B M20K Disk II store) on `origin/main` (`fa884c482` including `#500` ATAPI CD-ROM, `#508` `CACHE_FORMAT=4` static baseline caching, and `#511` 2048-beat / 511-credit `fes_de25_min_scanout` FIFO), sealed with Quartus Prime Pro `26.3.0 Build 114` (`format: 2`, `package_timing_admission: true`, `control_build_id=c764fb0ccc35f887403f4808e7e86b2e`, `package_id=e1b810c4c5832b893fe48bac52ef0db9a06a2424a7640465879f745990d33664`, `root_qdb_sha256=44a0b7b716f175c9258884b858134f88119c56715024a61e60e229f7a4e163d4`, `pof0=0x01000000` / `ca01458968628c0a98254514a21c013c38b0d8c6f6185e0c3e3dce54501c5d01`, `100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 11 revisions, `--verify` clean; `persona_apple2_b2` total design `8,862 / 46,800` ALMs (19%), `11,436` regs, `152 / 358` RAM Blocks (42%), `0 / 188` DSPs):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,359,872` B) | `19` | `0` | `0` | `+0.007 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `712,704` B) | `19` | `0` | `0` | `+0.007 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,044,480` B) | `19` | `0` | `1` | `+0.007 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,387,392` B, 256 MiB HPS window) | `19` | `0` | `12` | `+0.004 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `757,760` B) | `19` | `0` | `1` | `0.000 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `864,256` B) | `19` | `0` | `1` | `+0.005 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,101,824` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.007 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,425,408` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.007 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `fes.pcxt-dos` (`persona_pcxt.rbf`, `1,409,024` B, 73,728 B ROM + HPS DDR window) | `19` | `0` | `1` | `+0.003 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,380,352` B, 192 KiB ROM + HPS DDR window/floppy) | `19` | `0` | `2` | `0.000 ns` |
| `persona_apple2_b2` | `0xc003000a` | `fes.apple2` (`persona_apple2.rbf`, `978,944` B, 16 KiB ROM + 143,360 B M20K Disk II store) | `19` | `0` | `1` | `+0.007 ns` |

### 11-Persona Sealed Build (`c34b79d49994d1d6ea954cc7db04f515`)
Adds `pc286` (`0xc003000b`, `fes.pc286`, built-in 96 KiB M20K VGA+AT BIOS ROM, 256 MiB HPS DDR window, `fes.computer` `1.1` `caps=0x01013009`) and preserves `pc386_presenter` in `persona_486sx_b2` on `origin/main` (`3e1554c9f` including `#533` per-persona cache isolation), sealed with Quartus Prime Pro `26.3.0 Build 114` (`format: 2`, `package_timing_admission: true`, `control_build_id=2c0f291a380a62c687e3ee1a39bc8c0a`, `package_id=d5065bd6c54f8bc1c0d7ac91a7b8d62324c7b7915e7670b673fa81d820580d4e`, `root_qdb_sha256=32c0b7eddd128cf49ab2bb83c1867fa4f31fe5381016bc75ebba2a7323b6062c`, `pof0=0x01000000` / `5270322639d95e21e07fa3627cf857ce08873bf587a3a3fe5c22647b6a12bc7a`, `100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 12 revisions, `--verify` clean; `persona_pc286_b2` total design `22,931 / 46,800` ALMs (49%), `27,651` regs, `86 / 358` RAM Blocks (24%), `14 / 188` DSPs (7%)):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,363,968` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `716,800` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,052,672` B) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,371,008` B, 256 MiB HPS window) | `19` | `0` | `12` | `0.000 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `757,760` B) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `868,352` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,105,920` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,413,120` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `fes.pcxt-dos` (`persona_pcxt.rbf`, `1,404,928` B, 73,728 B ROM + HPS DDR window) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,388,544` B, 192 KiB ROM + HPS DDR window/floppy) | `19` | `0` | `2` | `0.000 ns` |
| `persona_apple2_b2` | `0xc003000a` | `fes.apple2` (`persona_apple2.rbf`, `991,232` B, 16 KiB ROM + 143,360 B M20K Disk II store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_pc286_b2` | `0xc003000b` | `fes.pc286` (`persona_pc286.rbf`, `2,027,520` B, 96 KiB M20K ROM + HPS DDR window + paged ATA) | `19` | `0` | `2` | `+0.002 ns` |

### 14-Persona Sealed Build (`c1f091f61e37c24289cad1b4f091fc23`)
Adds `sg1000` (`0xc003000c`, `fes.sg1000`, `fes.application` `1.0` `caps=0x0036`, 16 KiB `fes.media.blob`), `coleco` (`0xc003000d`, `fes.coleco`, `fes.application` `1.0` `caps=0x007e`, built-in 8 KiB reset ROM + 32 KiB `fes.media.blob`/`blob-stream`), and `sms` (`0xc003000e`, `fes.sms`, `fes.simple-computer` `1.0` `caps=0x001f`, 32 KiB `fes.media.blob`/`blob-stream`), adds synchronous PR-slot reset (`reset_q`) to `pc286`, `sg1000`, `coleco`, and `sms` GP mailboxes (preventing Agilex 5 PR state retention across hot swaps), plus `#546`-compatible `persona_c64.py` / `persona_spectrum.py` staging, sealed with Quartus Prime Pro `26.3.0 Build 114` (`format: 2`, `package_timing_admission: true`, `control_build_id=2c0f291a380a62c687e3ee1a39bc8c0a`, `package_id=c2d61bc3cc4bb1dbed5a85c756ac34523ee5f4bd92239cea255aa9f7380f85ac`, `root_qdb_sha256=32c0b7eddd128cf49ab2bb83c1867fa4f31fe5381016bc75ebba2a7323b6062c`, `pof0=0x01000000` / `5270322639d95e21e07fa3627cf857ce08873bf587a3a3fe5c22647b6a12bc7a`, `100.00%` static `root_partition` reuse, `0/19` negative STA rows across all 15 revisions, `--verify` clean; `persona_pc286_b2` total design `22,904 / 46,800` ALMs (49%), `27,736` regs, `86 / 358` RAM Blocks (24%), `14 / 188` DSPs (7%); `persona_sg1000_b2` total design `9,150 / 46,800` ALMs (20%), `10,755` regs, `85 / 358` RAM Blocks (24%), `0 / 188` DSPs; `persona_coleco_b2` total design `9,026 / 46,800` ALMs (19%), `10,878` regs, `107 / 358` RAM Blocks (30%), `0 / 188` DSPs; `persona_sms_b2` total design `9,684 / 46,800` ALMs (21%), `11,419` regs, `116 / 358` RAM Blocks (32%), `0 / 188` DSPs):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,363,968` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `716,800` B) | `19` | `0` | `0` | `+0.002 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,052,672` B) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,420,160` B, 256 MiB HPS window) | `19` | `0` | `12` | `0.000 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `757,760` B) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `868,352` B) | `19` | `0` | `1` | `+0.001 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,105,920` B, 16 KiB ROM + 128 KiB M20K store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,413,120` B, 36 KiB ROM + 174,848 B M20K D64 store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `fes.pcxt-dos` (`persona_pcxt.rbf`, `1,404,928` B, 73,728 B ROM + HPS DDR window) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,388,544` B, 192 KiB ROM + HPS DDR window/floppy) | `19` | `0` | `2` | `0.000 ns` |
| `persona_apple2_b2` | `0xc003000a` | `fes.apple2` (`persona_apple2.rbf`, `991,232` B, 16 KiB ROM + 143,360 B M20K Disk II store) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_pc286_b2` | `0xc003000b` | `fes.pc286` (`persona_pc286.rbf`, `2,031,616` B, 96 KiB M20K ROM + HPS DDR window + paged ATA) | `19` | `0` | `2` | `+0.002 ns` |
| `persona_sg1000_b2` | `0xc003000c` | `fes.sg1000` (`persona_sg1000.rbf`, `978,944` B, 16 KiB `fes.media.blob` + M20K VDP/media RAM) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_coleco_b2` | `0xc003000d` | `fes.coleco` (`persona_coleco.rbf`, `946,176` B, 8 KiB reset ROM + 32 KiB `fes.media.blob`/`blob-stream`) | `19` | `0` | `1` | `+0.002 ns` |
| `persona_sms_b2` | `0xc003000e` | `fes.sms` (`persona_sms.rbf`, `1,011,712` B, 32 KiB `fes.media.blob`/`blob-stream` + Mode 4 VDP) | `19` | `0` | `1` | `+0.002 ns` |

### 14-Persona Sealed Build with HDMI I2S Audio (`bc8a028b5a39acdf362747d53dfbed4e`)
Wires `machine_pll` (`CLOCK1_50` -> `12.288 MHz` `outclk_1`) and `fes_de25_machine_audio` in `pr_base_b2` to `mux_latched_audio` and `{HDMI_MCLK, HDMI_SCLK, HDMI_LRCLK, HDMI_I2S}` (preserving `INTERFACE_SPEC`, `CLOCK_RESET_SPEC`, and all frozen DE25 audio RTL/IP files; `#619`), sealed with Quartus Prime Pro `26.3.0 Build 114` (`format: 2`, `package_timing_admission: true`, `control_build_id=447424b3e0680408a19fa14b8e3b6764`, `package_id=70a2f4debb9c226ed4861f01fd42353331664844fdd42f6879447556cfdd3a77`, `root_qdb_sha256=66423df890aa98a85b5215258a9314d6e9e4cadd740cc81dda13cf0c9a5a947f`, `pof0=0x01000000` / `b4039267b8b3a39a5520ad04ec10cb8a114f31d40cc71bc13222e62b8634a728`, `100.00%` static `root_partition` reuse, `0/24` negative STA rows across all 15 revisions, `--verify` & `--verify-archive` clean, `de25-hdmi-pr-shell-14p.fhshell` SHA-256 `32ffb9f0b0a4b325330863464832035fc66749efa17a66594f2520d344762c1a`):

| Revision | Persona ID | Core / Role | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | static base (`shell.core.rbf`, `1,368,064` B) | `24` | `0` | `0` | `+0.003 ns` |
| `persona_idle_b2` | `0xc0030001` | `fes.menu` (`persona_idle.rbf`, `712,704` B) | `24` | `0` | `0` | `+0.003 ns` |
| `persona_zx81_b2` | `0xc0030002` | `fes.zx81` (`persona_zx81.rbf`, `1,052,672` B) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_486sx_b2` | `0xc0030003` | `fes.pc386` (`persona_486sx.rbf`, `3,432,448` B, 256 MiB HPS window) | `24` | `0` | `6` | `+0.002 ns` |
| `persona_pong_b2` | `0xc0030004` | `fes.pong` (`persona_pong.rbf`, `757,760` B) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_riscv_b2` | `0xc0030005` | `fes.riscv` (`persona_riscv.rbf`, `864,256` B) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `fes.spectrum` (`persona_spectrum.rbf`, `1,105,920` B, 16 KiB ROM + 128 KiB M20K store) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_c64_b2` | `0xc0030007` | `fes.c64` (`persona_c64.rbf`, `1,433,600` B, 36 KiB ROM + 174,848 B M20K D64 store) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `fes.pcxt-dos` (`persona_pcxt.rbf`, `1,404,928` B, 73,728 B ROM + HPS DDR window) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `fes.atari-st` (`persona_atari_st.rbf`, `1,392,640` B, 192 KiB ROM + HPS DDR window/floppy) | `24` | `0` | `2` | `+0.001 ns` |
| `persona_apple2_b2` | `0xc003000a` | `fes.apple2` (`persona_apple2.rbf`, `987,136` B, 16 KiB ROM + 143,360 B M20K Disk II store) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_pc286_b2` | `0xc003000b` | `fes.pc286` (`persona_pc286.rbf`, `2,039,808` B, 96 KiB M20K ROM + HPS DDR window + paged ATA) | `24` | `0` | `2` | `+0.003 ns` |
| `persona_sg1000_b2` | `0xc003000c` | `fes.sg1000` (`persona_sg1000.rbf`, `962,560` B, 16 KiB `fes.media.blob` + M20K VDP/media RAM) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_coleco_b2` | `0xc003000d` | `fes.coleco` (`persona_coleco.rbf`, `946,176` B, 8 KiB reset ROM + 32 KiB `fes.media.blob`/`blob-stream`) | `24` | `0` | `1` | `+0.003 ns` |
| `persona_sms_b2` | `0xc003000e` | `fes.sms` (`persona_sms.rbf`, `1,011,712` B, 32 KiB `fes.media.blob`/`blob-stream` + Mode 4 VDP) | `24` | `0` | `1` | `+0.000 ns` |

## Live DE25-Nano Hardware Acceptance (`de25-cbl` / `TRWU8CBL`)
Verified live on `de25-cbl` at code commit `1d9134ab1` using `de25-hdmi-pr-shell` against
the sealed 5-persona bundle (`--verify-only` + `--run-cycle` with persistent 720p60 scanout
and MS2109 HDMI frame capture at every stage, `underflows=0 faulted=0` throughout):
- `idle`: continuous 720p60 SMPTE color bars (`seq=1`).
- `zx81`: GP `caps=0x680f`, live Sinclair `[K]` prompt over HDMI.
- `486sx`: 256 MiB HPS DDR SMMU window granted while frozen, GP `caps=0x3109`, live Bochs VGABios/BIOS POST over HDMI.
- `pong`: dual-clock `fes_gp_crossing` (`100 MHz` <-> `74.25 MHz`), GP `caps=0x000f`, live 720p Pong paddles, ball, and `0  0` score.
- `riscv`: dual-clock `fes_gp_crossing` (`100 MHz` <-> `74.25 MHz`), GP `caps=0x0003`, live `FES RV32I` RGB332 gradient, border, banner, and center timer-interrupt square.
- `idle_return` (`hot_swaps=8`) + `shutdown_ok`: clean return to color bars and teardown, followed by byte-exact stock `LINUX.ITB`/`Image`/`DTB` restore and `scripts/de25_restore.py` **21/21 PASS**.

Milestone #3 (`.fhshell` packaging, Ed25519 signing/trust policy, trusted-root `mister-runtime` admission, and FogCast host+target store/selection APIs) verified live on `de25-cbl` (`TRWU8CBL`):
- Signed, wrong-key, and unsigned `.fhshell` archives generated from the sealed 5-persona bundle (`package_id=aa8596db9a84341633b856f00e5119dc9ec93016f908e90304db4bb50a599ed5`, `key_id=2350fadd8e251780`).
- Direct C++ `mister-runtime` socket start with an untrusted path fails closed (`invalid_package`).
- With `hdmi_pr_shell_trust_keys` + `hdmi_pr_shell_require_signature = true`, FogCast `POST /api/v1/session/hdmi-pr-shell` untrusted-path start and unsigned/wrong-key `.fhshell` uploads fail closed (`400 BAD_REQUEST`); signed `.fhshell` install returns `201` (idempotent `200`), `PUT .../selection` selects `aa8596db...`, `DELETE` while selected returns `409 HDMI_PR_SHELL_SELECTED`, empty-args `{"action":"start"}` auto-resolves the selected bundle and reports `package_id` + `signature_key_id`, full 5-persona `8`-hot-swap cycle (`zx81`, `486sx`, `pong`, `riscv`) with MS2109 HDMI captures + `shutdown` -> `idle` passes, stock boot restores byte-exact, and `scripts/de25_restore.py` passes **21/21**.

Live interactive persona driver and Protocol 2 acceptance verified on `de25-cbl` (`TRWU8CBL`) at code commit `ed2818e85`:
- `De25HdmiPrShellSession` attaches `FesGpCoreDriver`, runs `ZeroPc386GuestMemory` + `SetWallClock` for `486sx`, exposes `ActiveFesGpDriver()` / `ReportPc386Floppies()` / `NativeInputSession` / `NativeHardware` capabilities (`de25-hdmi-pr-shell-v1`), populates Protocol 2 `active_package` (`volatile`) and `capabilities.active_interfaces` / `media_units` (withholding unwired `fes.video.session-display`), and flushes unsaved state (`FlushSave()`) before switching or shutting down an active persona so `mister-agent` and `fogcast-api` reconcile `GET /api/v1/session` to `active` (`runtime_input.kind=described`).
- Verified end-to-end across all 5 personas (`hot_swap_count=5`, MS2109 HDMI captures for all 6 states + `stop_to_idle` + `shutdown`): `zx81` (`fes.zx81`, live `set_keyboard_hid` typing `NEW BL`, `set_controller`, unit-0 tape `insert_media`/`eject_media`), `486sx` (`fes.pc386`, 256 MiB HPS window, paged ATA unit-0 `1 MiB..2048 MiB`, `fes.fabric.de25-ata-paged` + `fes.fabric.de25-hps-window`, `set_keyboard_hid`, `send_mouse_relative`, live Bochs VGABios/BIOS POST), `pong` (`fes.pong`, `fes.simple-game` `1.0`), and `riscv` (`fes.riscv`, `fes.application` `1.0`), followed by byte-exact stock restore and `scripts/de25_restore.py` **21/21 PASS**.

HDMI I2S audio acceptance (`#619`) verified live on `de25-j8g` (`TRWU8J8G`) inside FesOS (`--pr-shell`, commit `de416ad56`, `hw:CARD=MS2109,DEV=0` capture via `AudioRecorder("D25")`):
- `idle`: `39` windows (3 s); after window 0's MS2109 stream startup click (`851.1` RMS), windows `1..38` are all `0.0` RMS (`silent: true`, `mean_db=-47.7`, `max_db=-10.2`).
- `spectrum` (`440.92 Hz` Z80 beeper ROM): `49` windows (4 s); `judge_audio` **PASS** (`440.0 Hz` held `4.8 s`, mean `440.62 Hz`, range `440.0–445.0 Hz`, RMS `5257.1–5270.9`, mean `5262.9`, `mean_db=-15.9`, `max_db=-12.3`), distinct HDMI frame, clean `shutdown -> 200`, `DELETE -> 204`, `reboot -> 202`, `0` panics, and verified restore (`de25_restore` **21/21**, `syssmoke` **11/11**).

### 14-Persona MENU Audio FIFO Sealed Build (`7adcc011e7576443cdf0df221c787d9e`)
Adding the 2048-deep M20K stereo 48 kHz PCM FIFO (`fes_menu_audio_fifo`, `USE_EXT_POP=1'b1` paced by a 2-FF `async_reg` rising-edge detector on `pr_audio_lrclk` with a 3-frame `drain_cnt` before asserting `hold`, exposed at `fes_pr_bridge.computer` offset `0x0c` / clear `0x08[0]`, commit `5b70058746f0484d852459ae24fb2feb6aabfc27`), sealed with Quartus Prime Pro `26.3.0 Build 114` (`package_timing_admission: true`, `control_build_id=855a89aa3f0a65bd28f4c0ee944927a8`, `package_id=2a2ba1eb44269f61f96bae0bd7d15e48d9cff104dedadfcdf6af4906c80c6770`, `root_qdb_sha256=29366c3860e84a033b6c6d9d301e68802ae8e055642c249af80543df2f94777a`, `pof0=0x01000000` / `067947014fd195b3e48e57feede1b861b6766bbe4bd1169299b1133849398b61`, `100.00%` static `root_partition` reuse, `integrity: OK` on all 14 personas, `0/24` negative STA rows across all 15 revisions):

| Revision | Persona ID | Artifact (`bytes`) | `sta_rows` | Negative STA Rows | Critical Warnings | Worst STA Slack |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `pr_base_b2` | — | `shell.core.rbf` (`1,372,160` B) | `24` | `0` | `0` | `+0.002 ns` |
| `persona_idle_b2` | `0xc0030001` | `persona_idle.rbf` (`716,800` B) | `24` | `0` | `0` | `+0.002 ns` |
| `persona_zx81_b2` | `0xc0030002` | `persona_zx81.rbf` (`1,052,672` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_486sx_b2` | `0xc0030003` | `persona_486sx.rbf` (`3,371,008` B) | `24` | `0` | `6` | `+0.002 ns` |
| `persona_pong_b2` | `0xc0030004` | `persona_pong.rbf` (`757,760` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_riscv_b2` | `0xc0030005` | `persona_riscv.rbf` (`872,448` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_spectrum_b2` | `0xc0030006` | `persona_spectrum.rbf` (`1,105,920` B) | `24` | `0` | `1` | `+0.000 ns` |
| `persona_c64_b2` | `0xc0030007` | `persona_c64.rbf` (`1,429,504` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_pcxt_b2` | `0xc0030008` | `persona_pcxt.rbf` (`1,404,928` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_atari_st_b2` | `0xc0030009` | `persona_atari_st.rbf` (`1,392,640` B) | `24` | `0` | `2` | `+0.001 ns` |
| `persona_apple2_b2` | `0xc003000a` | `persona_apple2.rbf` (`978,944` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_pc286_b2` | `0xc003000b` | `persona_pc286.rbf` (`2,027,520` B) | `24` | `0` | `2` | `+0.001 ns` |
| `persona_sg1000_b2` | `0xc003000c` | `persona_sg1000.rbf` (`966,656` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_coleco_b2` | `0xc003000d` | `persona_coleco.rbf` (`958,464` B) | `24` | `0` | `1` | `+0.002 ns` |
| `persona_sms_b2` | `0xc003000e` | `persona_sms.rbf` (`1,011,712` B) | `24` | `0` | `1` | `+0.002 ns` |

MENU audio FIFO acceptance (`#211` / `#691`) verified live on `de25-j8g` (`TRWU8J8G`) at commit `5b70058746f0484d852459ae24fb2feb6aabfc27` (`shell.core.rbf` sha256 `4714afbf9852f2ca40a14ad086f18f6fe3012372ac39b5a30e742b5c0ed4b578`, `.fhshell` sha256 `dc4dd66d025a4fcdb549b7589175ca3fe603d9026cc8c5bfab4d19fe40bafe95`, `AudioRecorder("D25")`):
- Pre-boot Linux `0x1030c` probe (with `/dev/fes-de25-scanout` active 720p60 frame `1920x1080`, `luma=31.92`, `pr_frozen=1`):
  - CSR identity/idle: `BUILD_ID=855a89aa3f0a65bd28f4c0ee944927a8`, `0x10308=4`, `0x1030c=0x4d411000` (`magic=0x4d41`, `empty=1`, `level=0`).
  - Idle silence: `34` windows, `tail_max_rms=0.00` (`mean_db=-91.0`, `max_db=-90.3`).
  - `440.0 Hz` stereo sine (`168,000` samples): drained in `3.500785 s` (**`47,989.2 Hz`**, matching `12.288136 MHz / 256`), `judge_audio` **PASS** (`peak_rms=9899`, `440.0 Hz` held `3.4 s`, `median_loud_hz=440`, `36` sustained windows / `60` total, `mean_db=-12.7`, `max_db=-7.4`), trailing 5 windows `0.00` RMS (`drain_cnt` + `hold` reassert verified).
  - Clear (`0x10308[0]=1`): `0x4d4101f1` (level `497`, `empty=0`) -> `0x4d411000` (level `0`, `empty=1`).
- TamaGo `--pr-shell` regression (`de25-hdmi-pr-shell-14p.fhshell`, `u-boot.itb` `865be3480e047ff252a270f70478f16995be6e8cfc5524f7b1515f2384a3734a`):
  - `idle`: `1920x1080` (`luma=78.96`), `39` windows all `0.0` RMS (`mean_db=-91.0`, `max_db=-91.0`).
  - `spectrum` (`440.92 Hz` Z80 beeper ROM): distinct `1920x1080` frame (`luma=20.18`), `49` windows, `judge_audio` **PASS** (`peak_rms=5268`, `440.0 Hz` held `4.8 s`, mean `440.62 Hz`, range `440.0–445.0 Hz`, `mean_db=-15.9`, `max_db=-12.3`), clean `shutdown -> 200`, `DELETE -> 204`, `reboot -> 202`, `0` panics, and verified restore (`de25_restore` **21/21**, `de25_boot_rerecord`, `syssmoke` **11/11**).

## Sealed Producer & Verifier
Build and verify sealed `HPS FIRST` static base + `slot0` persona bundles using
Quartus Prime Pro `26.3.0 Build 114`:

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

### Bundle schema and `control_build_id`
`manifest.json` `format` is the bundle schema version; the current one is `2`.
The `de25-hdmi-pr-shell-v1` contract name and the PR control interface version
are separate and do not change with it.

Format 2 derives `control_build_id`, the controller BUILD_ID compiled into the
static shell, from the static shell alone. Changing only a persona leaves it the
same. The manifest's `static_shell` object holds:

- `source_inputs`: the build-record digests under the static roots
  (`STATIC_SOURCE_ROOTS` plus the producer's script imports). These include the
  static RTL, the idle slot, `quartus.lock`, and `hps/vendor.lock.toml`, which
  pins the vendor archive. The persona-only wrappers and SDCs in this directory
  (`PERSONA_SHELL_FILES`) are left out, as is the persona tooling the record
  always carries (`PERSONA_TOOL_ROOTS`). Each non-idle persona declares its
  spec, persona-only shell files, source roots, and staging in its own
  `boards/de25nano/producers/hdmi_pr_personas/persona_<pid>.py` module, and
  `hdmi_pr_shell_personas.py` / `persona_staging.py` discover those modules
  dynamically; adding or editing one persona stays out of the static identity
  and out of every other persona's owned inputs. Other files under static
  roots remain static.
- `tools`: every Quartus tool identity.
- `parameters`: device, programming profile, HPS initialization, Logic Lock
  regions, interface and clock/reset digests, clocks, and source-closure policy.

`control_build_id` is the first 32 hex digits of
`SHA-256("fes-de25-hdmi-pr-static-control-v1" || 0x00 || canonical_json(static_shell))`.
Canonical JSON uses sorted keys, no whitespace, and ASCII escapes.

The full `build_id` still identifies the whole bundle, personas included.
`execution_sha256` is left out of the static identity because it hashes the
build host.

Every verifier checks that `static_shell` is a projection of `build-inputs.json`:
each source digest, the tools, and each static parameter must match. The
verifiers are this producer, FogCast `internal/hdmiprshell`, libmister-runtime
`de25_hdmi_pr_shell.cpp` and FesOS `prshell`. All of them refuse format 1
bundles, and a format 2 bundle whose `control_build_id` uses the old
`build_id` derivation. Format 1 bundles must be rebuilt.

### Build cache
The producer reuses compiled parts across runs. It compiles `pr_base_b2` only
when the static snapshot is not cached, and compiles only the personas without
a cache entry. It then signs off and seals the bundle from cached and fresh
parts together. A cached part gives the same bundle bytes as a fresh build of
the same inputs.

- Location: `--build-cache-dir`, else `$FES_DE25_HDMI_PR_CACHE_DIR`, else
  `$XDG_CACHE_HOME/fes/de25-hdmi-pr-shell` (`~/.cache/...`). The producer
  refuses a directory inside the source tree or overlapping
  `--toolchain-cache-root`. `--no-build-cache` compiles everything and neither
  reads nor writes the cache.
- Static snapshot entry (`static/<key>.json`): `root_b2.qdb`, the `pr_base_b2`
  assembler baselines (`pr_base_b2.slot0.pmsf`, `pr_base_b2.static.msf` and
  `pr_base_b2.sof`), the packaged `shell.core.rbf`, the `pr_base_b2` compile row
  (timing and SOF POF0 evidence) and the `shell.core.rbf` PFG integrity row. Its
  key is a SHA-256 over the manifest's `static_shell` (static source inputs,
  tools and parameters), so a persona-only change reuses it.
- Persona entry (`persona/<key>.json`): the persona's `slot0` RBF and its
  compile row (timing, root-partition reuse, `slot0` integrity and POF0). Its key
  binds the static key, `root_qdb_sha256`, the persona spec and the persona's
  own record inputs: its `hdmi_pr_personas/persona_<pid>.py` module, its roots,
  its persona-only shell files and the persona tooling. Adding or editing one
  persona preserves both the static snapshot entry and every other persona's
  cache entry.
- File bytes live in `blobs/<sha256>`. Every file and entry is written to
  `tmp/`, fsynced and renamed into place.
- On reuse the producer re-hashes every blob as it copies it and re-runs the
  sign-off row checks on the cached evidence. An entry whose bytes, identity or
  `root_qdb_sha256` differ is rejected and that part is rebuilt.
- The producer writes entries only after the whole build passes sign-off and the
  end-of-build input re-check. A failed build caches nothing.
- `build-summary.json` records the cache directory, each part's key, whether
  it came from `cache` or was `compiled`, any rejection reason,
  `compiled_revisions` and `parts_sha256`. The sealed bundle format does not
  change.
