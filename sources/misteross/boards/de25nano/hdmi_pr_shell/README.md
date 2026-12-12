# DE25 Persistent HDMI+PR Shell (`de25-hdmi-pr-shell-v1`)

Promoted Stage B2 static shell and dynamic `slot_inst` persona wrappers for the
Terasic DE25-Nano (`A5EB013BB23BE4SCS`).

## Architecture & Boundary
- **Static base (`pr_base_b2`)**: Keeps HPS, 128-bit `fes_scanout` (720p60 continuous
  scanout + audio I2S), `fes_pr_control` (`0x10700`), `fes_pr_bridge` computer mailbox
  (`0x10300`) and 256 MiB SMMU DDR window control (`0x10400`), `fes_hdmi_pr_shell_bus`,
  and freeze-safe `fes_hdmi_pr_video_mux` resident across partial reconfiguration.
- **Reviewed Logic Lock `slot_inst` region**: placement `X2 Y5 X100 Y49`, routing
  `X1 Y4 X101 Y50` (~83% of fabric).
- **Personas**:
  - `idle` (`0xc0030001`, `fes.menu`, `persona_idle_b2` / `hdmi_pr_realcore_slot_idle`)
  - `zx81` (`0xc0030002`, `fes.zx81`, `persona_zx81_b2` / `hdmi_pr_realcore_slot_zx81`)
  - `486sx` (`0xc0030003`, `fes.pc386`, `persona_486sx_b2` / `hdmi_pr_realcore_slot_486sx`)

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
```
