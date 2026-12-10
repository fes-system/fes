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

Normal `vendor.lock.toml` boot artifacts remain unchanged until baseline FIT
promotion is approved separately.
