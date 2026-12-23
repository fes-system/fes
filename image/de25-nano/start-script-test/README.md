# Test of the DE25-Nano start script

`scripts/de25_boot_script.py` makes the script with which U-Boot starts Linux.
One card has to work in a board with the factory flash (the FPGA starts first)
and in one with FES's flash (the processor starts first). The script asks the
board. The reasons are beside `START_ORDER_CHECK` in
`scripts/de25_boot_contract.py`.

| Start | FPGA configured | Firmware running | Splash | FPGA manager |
| --- | --- | --- | --- | --- |
| Factory flash | yes | not 26.3.0 | no | off |
| Flash changed, power not switched off yet | yes | not 26.3.0 | no | off |
| FES flash, power switched on | no | not asked | yes | on |
| FES flash, restart with a core loaded | yes | 26.3.0 | yes | on |
| Any, no answer | yes | none | no | off |

`run.py` runs the script in U-Boot in a virtual machine, with these stand-ins:
`monitor.S` for the secure monitor, `fpga.c` for the `fpga` command, `kernel.S`
for Linux. It also compares `ask-firmware.S` with the words in the script. It
can't show that a real board gives the expected answers, and the virtual machine has
no caches.

U-Boot has to be the board's source (terasic/u-boot-socfpga, commit
d0f8813fd6bf8191d49c8b8d2035ffd2ae10c413), since the script depends on its
shell and commands. Build it once, with `CROSS` set to the prefix of an AArch64
compiler and `OUT` to a new directory:

```sh
cp image/de25-nano/start-script-test/fpga.c "$UBOOT/cmd/fes_test_fpga.c"
echo 'obj-y += fes_test_fpga.o' >> "$UBOOT/cmd/Makefile"
make -C "$UBOOT" O="$OUT" CROSS_COMPILE="$CROSS" qemu_arm64_defconfig
"$UBOOT/scripts/config" --file "$OUT/.config" --set-val TEXT_BASE 0x60000000 \
  -d HUSH_MODERN_PARSER -e HUSH_OLD_PARSER -d CMD_SETEXPR_FMT -d CMD_DATE -d TIMESTAMP \
  -d CMD_FPGA -d FPGA -d EFI_LOADER -d TOOLS_MKEFICAPSULE -e CMD_GO -e CMD_CACHE \
  -e CMD_SETEXPR -e CMD_FDT -e MMC -e MMC_PCI -e MMC_SDHCI -e MMC_SDHCI_SDMA --set-val BOOTDELAY 0
make -C "$UBOOT" O="$OUT" CROSS_COMPILE="$CROSS" olddefconfig u-boot.bin
python3 image/de25-nano/start-script-test/run.py --uboot "$OUT" --cross "$CROSS" \
  --dtb socfpga_agilex5_de25_nano.dtb --work NEW-DIRECTORY
```
