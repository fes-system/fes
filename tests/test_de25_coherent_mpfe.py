import pathlib
import re
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
DRIVER = ROOT / "image/kernel/fes-de25-coherent/fes_de25_coherent.c"


def extract_helper(source: str) -> str:
    marker = "static int ensure_agilex5_f2soc_ready(void)"
    if source.count(marker) != 1:
        raise AssertionError("expected exactly one ensure_agilex5_f2soc_ready()")
    start = source.index(marker)
    end = source.index("\n}\n", start) + 3
    return source[start:end]


class De25CoherentMpfeContractTests(unittest.TestCase):
    def test_constants_readonly_guard_and_qspi_diagnostic(self):
        source = DRIVER.read_text(encoding="utf-8")
        for line in (
            "#define AGILEX5_RSTMGR_BASE 0x10d11000ULL",
            "#define AGILEX5_RSTMGR_BRGMODRST_OFF 0x2cU",
            "#define AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC BIT(2)",
            "#define AGILEX5_SYSMGR_BASE 0x10d12000ULL",
            "#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF 0x14cU",
            "#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN BIT(0)",
            "#define AGILEX5_SYSMGR_MPFE_CONFIG_OFF 0x228U",
            "#define AGILEX5_SYSMGR_MPFE_STATUS_OFF 0x22cU",
            "#define AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL BIT(0)",
        ):
            self.assertIn(line, source)

        helper = extract_helper(source)
        # EL1 writes to MPFE_CONFIG / BRGMODRST crash DE25 kits (#1905).
        for forbidden in ("writel", "iowrite", "setbits", "clrbits", "arm_smccc_smc", "smc"):
            self.assertIsNone(
                re.search(rf"\b{forbidden}\b", helper),
                f"ensure_agilex5_f2soc_ready must stay read-only (found {forbidden})",
            )
        self.assertIn("QSPI boot flash", helper)
        self.assertIn("SYSMGR.MPFE_CONFIG[0]=1", helper)
        self.assertIn("0x10d12228", helper)
        self.assertNotIn("u-boot.itb", helper)

    @unittest.skipUnless(shutil.which("cc"), "C compiler required")
    def test_actual_helper_matrix(self):
        helper = extract_helper(DRIVER.read_text(encoding="utf-8"))
        harness = PRELUDE + helper + CASES
        with tempfile.TemporaryDirectory() as tmp:
            src = pathlib.Path(tmp) / "check_mpfe.c"
            exe = pathlib.Path(tmp) / "check_mpfe"
            src.write_text(harness, encoding="utf-8")
            subprocess.run(
                ["cc", "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", str(src), "-o", str(exe)],
                check=True,
                capture_output=True,
                timeout=30,
            )
            result = subprocess.run([str(exe)], check=True, capture_output=True, text=True, timeout=10)
            self.assertIn("PASS ensure_agilex5_f2soc_ready", result.stdout)


PRELUDE = r"""
#include <assert.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

typedef uint32_t u32;
#define __iomem
#define BIT(n) (1U << (n))
#define AGILEX5_RSTMGR_BASE 0x10d11000ULL
#define AGILEX5_RSTMGR_SPAN 0x40U
#define AGILEX5_RSTMGR_BRGMODRST_OFF 0x2cU
#define AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC BIT(2)
#define AGILEX5_SYSMGR_BASE 0x10d12000ULL
#define AGILEX5_SYSMGR_SPAN 0x240U
#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF 0x14cU
#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN BIT(0)
#define AGILEX5_SYSMGR_MPFE_CONFIG_OFF 0x228U
#define AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL BIT(0)

static u32 reg_rst, reg_sys_mpfe, reg_sys_f2s;
static int fail_rst, fail_sys;
static int rst_maps, sys_maps;
static int err_logs;
static char last_err[512];

static unsigned char rst_mem[0x40], sys_mem[0x240];

static void __iomem *ioremap(uint64_t base, unsigned int span) {
    (void)span;
    if (base == AGILEX5_RSTMGR_BASE) {
        if (fail_rst) return NULL;
        rst_maps++;
        return rst_mem;
    }
    if (base == AGILEX5_SYSMGR_BASE) {
        if (fail_sys) return NULL;
        sys_maps++;
        return sys_mem;
    }
    assert(!"unexpected ioremap base");
    return NULL;
}

static void iounmap(void __iomem *ptr) {
    if (ptr == rst_mem) rst_maps--;
    else if (ptr == sys_mem) sys_maps--;
    else assert(!"unexpected iounmap ptr");
}

static u32 readl(const void __iomem *ptr) {
    if (ptr == rst_mem + AGILEX5_RSTMGR_BRGMODRST_OFF) return reg_rst;
    if (ptr == sys_mem + AGILEX5_SYSMGR_MPFE_CONFIG_OFF) return reg_sys_mpfe;
    if (ptr == sys_mem + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF) return reg_sys_f2s;
    assert(!"unexpected readl offset");
    return 0;
}

#define pr_err(fmt, ...) do { \
    err_logs++; \
    snprintf(last_err, sizeof(last_err), fmt, __VA_ARGS__); \
} while (0)
"""

CASES = r"""
static void run_case(u32 mpfe, u32 brg, u32 f2s, int fr, int fs, int expected, int expect_err) {
    reg_sys_mpfe = mpfe;
    reg_rst = brg;
    reg_sys_f2s = f2s;
    fail_rst = fr;
    fail_sys = fs;
    rst_maps = sys_maps = err_logs = 0;
    last_err[0] = '\0';

    int ret = ensure_agilex5_f2soc_ready();
    assert(ret == expected);
    assert(rst_maps == 0 && sys_maps == 0);
    assert(err_logs == expect_err);
    if (expect_err) {
        assert(strstr(last_err, "QSPI boot flash") != NULL);
        assert(strstr(last_err, "0x10d12228") != NULL);
        assert(strstr(last_err, "u-boot.itb") == NULL);
    }
}

int main(void) {
    run_case(0x3b, 0x0, 0x3, 0, 0, 0, 0);
    run_case(0x3a, 0x0, 0x3, 0, 0, -EOPNOTSUPP, 1);
    run_case(0x3b, 0x4, 0x3, 0, 0, -EOPNOTSUPP, 1);
    run_case(0x3b, 0x0, 0x0, 0, 0, -EOPNOTSUPP, 1);
    run_case(0x3b, 0x0, 0x3, 1, 0, -ENOMEM, 0);
    run_case(0x3b, 0x0, 0x3, 0, 1, -ENOMEM, 0);
    puts("PASS ensure_agilex5_f2soc_ready");
    return 0;
}
"""


if __name__ == "__main__":
    unittest.main()
