# DE25 Agilex 5 BL31 PR Isolation Fix

In Terasic TF-A `580dcb5c4e10aa7daff2bf69d493c076a6d3e665`
(`plat/intel/soc/common/socfpga_sip_svc.c`), `intel_sip_handler` unconditionally
calls `mailbox_send_fpga_config_comp()` (SDM opcode `0x45`, triggering static
fabric isolation) for every `PLAT_SOCFPGA_AGILEX5` configuration request,
including partial reconfiguration (`PARTIAL_CONFIG`) and bitstream
authentication (`AUTHENTICATION`).

During partial reconfiguration of the `fes-expansion` slot inside a live
persistent HDMI+PR shell, asserting SDM isolation tears down active static
bridges/HPS clocks and stalls or blanks HDMI scanout while SDM never
re-asserts full `FPGA_CONFIG_COMPLETE`.

[agilex5-pr-skip-isolation.patch](agilex5-pr-skip-isolation.patch) skips
`mailbox_send_fpga_config_comp()` when `CONFIG_TEST_FLAG(flag, PARTIAL_CONFIG)`
or `CONFIG_TEST_FLAG(flag, AUTHENTICATION)` is set, preserving full-reconfiguration
isolation while keeping the static HDMI shell live during PR slot swaps.

`scripts/de25_pr_bl31_fix.py` authenticates the locked source transform,
compiled BL31 ELF/binary digests, and exact stock Terasic FIT template
(`bb6a48c7...`), replacing only the external ATF FIT slot (`atf_offset=929560`),
`data-size`, and CRC32 to produce `u-boot.itb` (`14e909c7...`) beside unmodified
`stock-u-boot.itb`.

Normal `vendor.lock.toml` boot artifacts remain unchanged when `--pr-bl31-bundle`
is omitted. `scripts/de25_kernel_platform.py` enables
`CONFIG_FES_DE25_STATIC_EXPANSION=y` and `"hdmi_pr_shell_contract":
"de25-hdmi-pr-shell-v1"` by default (pass `--no-static-expansion` only for
negative testing), and managed DE25 Linux images require that capability and
verify `/usr/share/fes/kernel-modules.json` against the built kernel's
`kernel_notes_sha256`. For live partial reconfiguration inside the persistent
shell, pass the verified PR BL31 bundle so `u-boot.itb` (`14e909c7...`) replaces
stock `u-boot.itb` deterministically across FAT/boot-contract checks (installed
as `/u-boot.itb` on Linux-only cards or `/FES/LINUX.ITB` on dual-boot cards):

```sh
python3 scripts/de25_owner_image.py \
  --base /absolute/de25-linux \
  --kernel /absolute/static-expansion-kernel \
  --pr-bl31-bundle /absolute/pr-bl31-bundle \
  --output /absolute/de25-owner-pr-image

python3 scripts/appliance_media.py build \
  --board de25-nano \
  --factory /absolute/static-expansion-factory \
  --vendor-boot /absolute/vendor-boot \
  --pr-bl31-bundle /absolute/pr-bl31-bundle \
  --release /absolute/release-directory \
  --bootstrap /absolute/bootstrap-directory \
  --output /absolute/de25-pr-card
```

(Or `APPLIANCE_PR_BL31_BUNDLE=/absolute/pr-bl31-bundle make appliance-media ...`.)
Both pipelines fail closed if `--pr-bl31-bundle` is paired with a kernel that does
not enable `CONFIG_FES_DE25_STATIC_EXPANSION=y`.
