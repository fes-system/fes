"""Install Dual-Boot Selector U-Boot sources and Kconfig settings into pinned Terasic U-Boot."""
import importlib.util
from pathlib import Path
import re
import shutil

HERE = Path(__file__).resolve().parent
DUALBOOT_DIR = HERE.parent
NANO_DIR = DUALBOOT_DIR.parent / "nano"
_prep_spec = importlib.util.spec_from_file_location("fes_nano_prepare", NANO_DIR / "prepare_uboot.py")
_prepare_uboot = importlib.util.module_from_spec(_prep_spec)
_prep_spec.loader.exec_module(_prepare_uboot)

DISABLE = (
    "NET", "NETDEVICES", "USB", "ENV_IS_IN_FAT", "ENV_IS_IN_UBI",
    "ENV_IS_IN_SPI_FLASH", "CMD_SAVEENV",
    "MMC_SDHCI_SDMA", "MMC_SDHCI_ADMA", "MMC_SDHCI_ADMA_64BIT",
    "SPL_MMC_SDHCI_SDMA", "SPL_MMC_SDHCI_ADMA",
    "MTD", "MTD_RAW_NAND", "SPI", "SPI_FLASH", "CADENCE_QSPI",
    "DMA", "SPL_DMA", "SPL_OS_BOOT", "SPL_OPENSBI",
    "DISTRO_DEFAULTS", "BOOTSTD", "EFI_LOADER",
    "CMD_EXT2", "CMD_EXT4", "CMD_BOOTFLOW", "CMD_SYSBOOT",
    "SPL_SPI", "SPL_SPI_FLASH_SUPPORT", "SPL_SPI_LOAD",
    "SPL_NAND_SUPPORT", "SPL_MTD", "SPL_DM_SPI_FLASH", "SPL_DM_SPI",
    "CMD_FPGA", "CMD_UBI", "CMD_UBIFS", "MTD_UBI", "SPL_RAM_DEVICE",
    "AUTOBOOT_KEYED", "AUTOBOOT_USE_MENUKEY", "AUTOBOOT_MENU_SHOW",
    "BOOT_RETRY", "BOOTCOUNT_LIMIT", "SYSRESET_PSCI",
)

ENABLE = (
    "NO_NET", "ENV_IS_NOWHERE", "AUTOBOOT", "USE_BOOTCOMMAND",
    "MMC", "MMC_WRITE", "CMD_MMC", "CMD_FAT", "FS_FAT", "FAT_WRITE",
    "SHA256", "LMB",
)


def prepare(source, trampoline_sha256, trampoline_size):
    """Patch pinned U-Boot source tree to build Dual-Boot Selector /u-boot.itb."""
    source = Path(source)
    reset = source / "drivers/reset/reset-socfpga.c"
    reset.write_text(_prepare_uboot.cold_reset_source(reset.read_text()))

    mk = source / "arch/arm/mach-socfpga/Makefile"
    mk_text = mk.read_text()
    start = mk_text.index("ifdef CONFIG_TARGET_SOCFPGA_AGILEX5\n")
    end = mk_text.index("ifdef CONFIG_TARGET_SOCFPGA_AGILEX7M\n", start)
    block = mk_text[start:end]
    block, count = re.subn(
        r"(?m)^obj-[^\n]*\+= (?:rsu|rsu_ll_qspi|rsu_misc|rsu_s10|smc_rsu_s10)\.o\n",
        "",
        block,
    )
    if count != 5:
        raise ValueError("dualboot selector flash/RSU object context changed")
    mk.write_text(mk_text[:start] + block + mk_text[end:])

    for src, dst in (
        (DUALBOOT_DIR / "dualboot_abi.h", "dualboot_abi.h"),
        (HERE / "selector.h", "selector.h"),
        (HERE / "selector.c", "selector.c"),
        (HERE / "cmd_fesdualboot.c", "cmd_fesdualboot.c"),
    ):
        shutil.copyfile(src, source / "cmd" / dst)

    makefile = source / "cmd/Makefile"
    makefile.write_text(makefile.read_text() + "\nobj-y += cmd_fesdualboot.o selector.o\n")

    board_header = source / "include/configs/socfpga_agilex5_de25_nano.h"
    text = board_header.read_text()
    anchor = "#include <configs/socfpga_soc64_common.h>\n"
    if text.count(anchor) != 1:
        raise ValueError("dualboot selector board header context changed")
    board_header.write_text(text.replace(
        anchor,
        anchor + "\n/* Dual-boot selector disables stock distro scripts; BOOTCOMMAND=fesdualboot. */\n"
        "#undef CFG_EXTRA_ENV_SETTINGS\n#define CFG_EXTRA_ENV_SETTINGS \"\"\n",
    ))

    dts = source / "arch/arm/dts/socfpga_agilex5_de25_nano-u-boot.dtsi"
    dts.write_text(dts.read_text() + """
/ {
    reserved-memory {
        fes_trampoline: firmware@80000000 {
            reg = <0x0 0x80000000 0x0 0x00200000>;
            no-map;
        };
        fes_spl_bss: spl-bss@bfe00000 {
            reg = <0x0 0xbfe00000 0x0 0x00200000>;
            no-map;
        };
    };
};
&board_config {
    board-0 {
        fes,dualboot-selector = <1>;
    };
};
""")
    return {
        "scope": "fes-dualboot-selector-v1",
        "trampoline_sha256": trampoline_sha256,
        "trampoline_size": trampoline_size,
    }
