# DE25-Nano Zero-QSPI Dual-Boot Chainloader

This directory holds the EL3 trampoline and selector U-Boot components that
allow a single DE25-Nano SD card on the existing Linux HPS-first QSPI boot
firmware (`linux-boot.hps.jic`) to boot either:

- **FES Linux** (`FES/LINUX.ITB`): the untouched locked Terasic vendor ATF,
  U-Boot, kernel, and rootfs, or
- **FES TamaGo** (`FES/UPLOAD.BIN`): the experimental bare-metal FES OS under
  `platform/embedded/`.

## Boot Flow Without Modifying QSPI

1. QSPI HPS-first SPL loads `/u-boot.itb` from FAT partition 1 (`mmc 0:1`).
2. `/u-boot.itb` places the EL3 Dual-Boot Trampoline at `0x80000000` (`atf`)
   and Selector U-Boot at `0x80200000` (`uboot`).
3. The trampoline relocates itself to free OCRAM (`0x40000..0x4C000`), saves
   SPL's `bl31_params` and SPL BSS header, samples `fes_nano_cold_begin()`,
   installs a minimal EL3 SMC vector table (`FES_DUALBOOT_SMC_QUERY`,
   `FES_DUALBOOT_SMC_EXEC`, `FES_DUALBOOT_SMC_SPLASH`), and drops to EL2 at
   `0x80200000`.
4. Selector U-Boot (`cmd/fesdualboot.c`) queries cold readiness, optionally
   loads `/splash.rbf` (when present on `mmc 0:1`) via `FES_DUALBOOT_SMC_SPLASH`
   while all FPGA-HPS bridges remain held in reset (`BRGMODRST[3:0] == 0xF`) and
   restores SDM SYSMGR remap registers before proceeding, reads `/FES/BOOT.CFG`,
   offers a 2-second UART1 (`ttyS0`, `0x10c02100`, 115200 8N1) override (`l` for
   Linux, `t` for TamaGo), clears any one-shot `next=` override in
   `/FES/BOOT.CFG` before launching the target OS, stages the selected FIT into
   DRAM `[0x84000000, 0xBF000000)`, disables caches, and calls
   `FES_DUALBOOT_SMC_EXEC`.
   Before launching TamaGo (`FES/UPLOAD.BIN`), Selector U-Boot checks
   `/FES/TRIAL.CFG`: a `pending` trial is armed (`attempts` decremented) on
   disk before jumping, while an unconfirmed `armed` trial (attempts exhausted)
   or corrupt `FES/TRIAL.CFG` automatically rolls back to `FES/UPLOAD.BAK`
   (only persisting `state=rolled_back` when `FES/UPLOAD.BAK` is present; if a
   prior rollback already promoted `FES/UPLOAD.BAK` onto `FES/UPLOAD.BIN`
   before `FES/TRIAL.CFG` was cleared, Selector U-Boot boots the promoted
   `FES/UPLOAD.BIN` so TamaGo can clear the marker).
   On warm/watchdog reset or missing/invalid `FES/UPLOAD.BIN` (and missing
   `FES/UPLOAD.BAK`), Selector U-Boot automatically falls back to `/FES/LINUX.ITB`.
5. For **Linux**, the trampoline copies vendor BL31/U-Boot/FDT to `0x80000000`
   / `0x80200000`, restores SPL's `bl31_params`, and branches in EL3.
6. For **TamaGo**, the trampoline verifies SHA-256 of staged BL31 and `fes-entry`,
   drains and resets SDHCI in EL3 via `fes_nano_cold_finish()` writing
   `fes_nano_cold_record` to OCRAM `0x3E000`, copies `atf`, `uboot+fdt`, and
   `fes-entry@0x96080000`, re-verifies loaded SHA-256s, restores `bl31_params`,
   sets `sp = 0x70000`, and branches to TamaGo BL31 with exact `x0..x4`
   arguments matching [nano_firmware_entry.inc](../firmware/nano_firmware_entry.inc).
