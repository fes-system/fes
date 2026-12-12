"""Unit tests for opt-in DE25-Nano --nano-worker-cpus firmware support."""
import hashlib
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
FW = ROOT / "platform/embedded/firmware"
NANO = ROOT / "platform/embedded/nano"
sys.path[:0] = [str(FW), str(NANO)]

import cold_profile  # noqa: E402
import fit_layout  # noqa: E402
import nano_firmware_call  # noqa: E402
import prepare_nano_owned  # noqa: E402


class NanoWorkerCpuTests(unittest.TestCase):
    def test_cold_worker_cpu_state_machine_and_platform_guards(self):
        cc_flags = [
            "cc", "-std=c11", "-Wall", "-Wextra", "-Werror",
            "-fsanitize=undefined", "-fno-sanitize-recover=all",
            "-I" + str(FW),
        ]
        with tempfile.TemporaryDirectory() as temp:
            base = Path(temp)
            cold_bin = base / "nano_cold_test"
            r = subprocess.run(
                cc_flags + [
                    *(str(FW / name) for name in (
                        "nano_cold.c", "nano_boot.c", "nano_bridges.c",
                        "nano_bridge_sip.c", "tests/nano_cold_test.c",
                    )),
                    "-o", str(cold_bin),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(r.returncode, 0, r.stderr)
            r = subprocess.run([str(cold_bin)], capture_output=True, text=True, check=False)
            self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
            self.assertRegex(r.stdout, r"^PASS [0-9]+ actual cold/PIO ownership cases")

            cold_mac_bin = base / "nano_cold_mac_supplier_test"
            r = subprocess.run(
                cc_flags + [
                    "-DFES_NANO_MAC_MENU_SUPPLIER=1",
                    *(str(FW / name) for name in (
                        "nano_cold.c", "nano_boot.c", "nano_bridges.c",
                        "nano_bridge_sip.c", "tests/nano_cold_test.c",
                    )),
                    "-o", str(cold_mac_bin),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(r.returncode, 0, r.stderr)
            r = subprocess.run([str(cold_mac_bin)], capture_output=True, text=True, check=False)
            self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
            self.assertRegex(r.stdout, r"^PASS [0-9]+ actual cold/PIO ownership cases")

            inc = base / "include"
            (inc / "drivers").mkdir(parents=True)
            (inc / "lib").mkdir()
            (inc / "common").mkdir()
            (inc / "arch_helpers.h").write_text(
                "#include <stdint.h>\n"
                "#define MODE_EL3 3\n"
                "#define GET_EL(v) (((v)>>2)&3)\n"
                "#define MPIDR_AFFLVL1_VAL(v) (((v)>>8)&255)\n"
                "uint64_t read_current_el(void);\n"
                "uint64_t read_mpidr(void);\n"
                "uint64_t read_sctlr_el3(void);\n"
                "void dsbsy(void);\n"
            )
            (inc / "drivers/delay_timer.h").write_text("void udelay(unsigned);\n")
            (inc / "lib/mmio.h").write_text(
                "#include <stdint.h>\n"
                "uint32_t mmio_read_32(uintptr_t);\n"
                "uint16_t mmio_read_16(uintptr_t);\n"
                "void mmio_write_32(uintptr_t,uint32_t);\n"
                "void mmio_write_16(uintptr_t,uint16_t);\n"
            )
            (inc / "common/debug.h").write_text(
                "#include <stdio.h>\n#define NOTICE(...) ((void)0)\n"
            )
            for mmu in (False, True):
                flags = []
                mode_header = base / "nano_cpu_mode.h"
                plat_src = FW / "nano_cold_platform.c"
                if mmu:
                    mode_header.write_text(
                        "#ifndef FES_NANO_CPU_MODE_H\n"
                        "#define FES_NANO_CPU_MODE_H\n"
                        "int fes_nano_mmu_platform_scope(void);\n"
                        "#define FES_COLD_CPU_MODE() fes_nano_mmu_platform_scope()\n"
                        "#define FES_COLD_CPU_MODE_FROM(value) fes_nano_mmu_platform_scope()\n"
                        "#endif\n"
                    )
                    plat_src = base / "nano_cold_platform.c"
                    plat_src.write_bytes((FW / "nano_cold_platform.c").read_bytes())
                    flags = ["-DFES_TEST_WORKER_MMU_SCOPE=1"]
                elif mode_header.exists():
                    mode_header.unlink()
                (inc / "fes_nano_cold_profile.h").write_text(
                    "#define FES_NANO_COLD_CHAIN {0x42,0x17}\n"
                    "#define FES_NANO_COLD_OWNER_SEED 17ULL\n"
                    "#define FES_NANO_WORKER_CPUS 1\n"
                )
                worker_bin = base / ("nano_worker_platform_mmu_test" if mmu else "nano_worker_platform_test")
                r = subprocess.run(
                    cc_flags + flags + [
                        "-DFES_NANO_COLD_SERIAL=1", "-DFES_NANO_WORKER_CPUS=1",
                        "-I" + str(inc),
                        str(plat_src),
                        *(str(FW / name) for name in (
                            "nano_cold.c", "nano_boot.c",
                            "nano_bridges.c", "nano_bridge_sip.c", "nano_sd.c",
                            "nano_mac.c", "nano_usb_service.c",
                            "tests/nano_worker_platform_test.c",
                        )),
                        "-o", str(worker_bin),
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(r.returncode, 0, r.stderr)
                r = subprocess.run([str(worker_bin)], capture_output=True, text=True, check=False)
                self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
                self.assertIn("PASS 6 host worker platform cases", r.stdout)

    def test_psci_worker_cpu_hooks_and_invalidation(self):
        fixture = r'''
#include <assert.h>
#include <stdint.h>
typedef uint64_t u_register_t;
typedef int psci_power_state_t;
#define PSCI_E_SUCCESS 0
#define PSCI_E_INVALID_PARAMS -2
#define PSCI_E_DENIED -3
#define PSCI_E_INTERN_FAIL -6
#define PLAT_SOCFPGA_AGILEX5 1
#define PLATFORM_MODEL PLAT_SOCFPGA_AGILEX5
#define CACHE_FLUSH 0
static unsigned invalidations, domain_on_calls, on_finish_calls, off_calls;
static uint64_t self_mpidr, admit_should_fail;
void fes_nano_bridge_platform_invalidate(void) { invalidations++; }
void mailbox_reset_cold(void) {}
void dcsw_op_all(int op) { (void)op; }
void invalidate_cache_low_el(void) {}
void flush_l3_dcache(void) {}
int is_valid_mpidr(u_register_t m) { return (m & ~0x300ULL) == 0ULL; }
typedef struct { int dummy; } entry_point_info_t;
int psci_validate_entry_point(entry_point_info_t *ep, uintptr_t e, u_register_t c) {
    ep->dummy = (int)(e ^ c); return PSCI_E_SUCCESS;
}
int fes_nano_platform_worker_cpu_on_admit(uint64_t m) {
    if (admit_should_fail) return -1;
    return (m == 0x200ULL || m == 0x300ULL) ? 0 : -1;
}
int fes_nano_platform_worker_cpu_authorized(uint64_t m) {
    return (m == 0x200ULL || m == 0x300ULL) ? 1 : 0;
}
int fes_nano_platform_worker_cpu_self_authorized(void) {
    return (self_mpidr == 0x200ULL || self_mpidr == 0x300ULL) ? 1 : 0;
}
int socfpga_pwr_domain_on(u_register_t mpidr) {
    domain_on_calls++;
    (void)mpidr;
    return PSCI_E_SUCCESS;
}
void socfpga_pwr_domain_off(const psci_power_state_t *s) { (void)s; off_calls++; }
void socfpga_pwr_domain_suspend(const psci_power_state_t *s) { (void)s; }
void socfpga_pwr_domain_on_finish(const psci_power_state_t *s) { (void)s; on_finish_calls++; }
void socfpga_pwr_domain_suspend_finish(const psci_power_state_t *s) { (void)s; }
void socfpga_system_off(void) {}
void socfpga_system_reset(void) {}
int socfpga_system_reset2(void) { return 0; }
'''
        frontend = r'''
static unsigned bookkeeping;
int psci_cpu_on_start(u_register_t target, entry_point_info_t *ep) {
    (void)ep; bookkeeping++; return socfpga_pwr_domain_on(target);
}
int psci_cpu_on(u_register_t target_cpu, uintptr_t entrypoint, u_register_t context_id) {
    (void)entrypoint; (void)context_id;
    return psci_cpu_on_start(target_cpu, 0);
}
'''
        main = r'''
int main(void) {
    psci_power_state_t st = 0;
    assert(fes_nano_cold_cpu_release_locked() == 1);

    /* Primary/unauthorized/invalid CPU_ON rejected without invalidating bridges. */
    assert(psci_cpu_on(0x400ULL, 0x84000000, 1) == PSCI_E_INVALID_PARAMS);
    assert(psci_cpu_on(0x000ULL, 0x84000000, 1) == PSCI_E_DENIED);
    assert(psci_cpu_on(0x100ULL, 0x84000000, 1) == PSCI_E_DENIED);
    assert(!bookkeeping && !domain_on_calls && !invalidations);

    /* Authorized worker CPU 2 succeeds with zero invalidation. */
    assert(psci_cpu_on(0x200ULL, 0x84000000, 1) == PSCI_E_SUCCESS);
    assert(bookkeeping == 1 && domain_on_calls == 1 && invalidations == 0);

    /* Direct domain_on for unauthorized CPU 1 invalidates and fails. */
    assert(socfpga_pwr_domain_on(0x100ULL) == PSCI_E_INTERN_FAIL);
    assert(invalidations == 1);

    /* Authorized secondary on_finish / off do NOT invalidate bridges; unauthorized DOES. */
    self_mpidr = 0x200ULL;
    socfpga_pwr_domain_on_finish(&st);
    socfpga_pwr_domain_off(&st);
    assert(on_finish_calls == 1 && off_calls == 1 && invalidations == 1);

    self_mpidr = 0x000ULL;
    socfpga_pwr_domain_on_finish(&st);
    socfpga_pwr_domain_off(&st);
    assert(invalidations == 3);

    /* System reset always invalidates bridges. */
    socfpga_system_reset();
    assert(invalidations == 4);
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            source = Path(temp) / "worker_psci.c"
            binary = Path(temp) / "worker_psci"
            source.write_text(
                prepare_nano_owned.psci_source(fixture, cold_serial=True, worker_cpus=True)
                + prepare_nano_owned.psci_frontend_source(frontend, worker_cpus=True)
                + main
            )
            r = subprocess.run(
                [
                    "cc", "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fsanitize=undefined", "-fno-sanitize-recover=all",
                    "-DFES_NANO_WORKER_CPUS=1", "-I" + str(FW),
                    str(source), "-o", str(binary),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(r.returncode, 0, r.stderr)
            r = subprocess.run([str(binary)], capture_output=True, text=True, check=False)
            self.assertEqual(r.returncode, 0, r.stderr + r.stdout)

        with self.assertRaisesRegex(ValueError, "worker CPUs require the cold serial profile"):
            prepare_nano_owned.psci_source(fixture, cold_serial=False, worker_cpus=True)

    def test_call_trace_pin_and_cold_profile_header_worker_flag(self):
        psci = """int psci_affinity_info(u_register_t target_affinity,
                               unsigned int lowest_affinity_level)
{
\tunsigned int target_idx;
\ttarget_idx = 0;
\tflush_cpu_data_by_index(target_idx,
\t\t\t\tpsci_svc_cpu_data.aff_info_state);
\treturn psci_get_aff_info_state_by_idx(target_idx);
}
"""
        sha = hashlib.sha256(psci.encode()).hexdigest()
        res = nano_firmware_call.psci_source(psci, expected_sha=sha)
        self.assertEqual(res.count("fes_nano_ram_call_trace("), 4)
        with patch.object(nano_firmware_call, "PSCI_SHA", sha):
            self.assertIn("fes_nano_ram_call_trace(", nano_firmware_call.psci_source(psci))

        # Check cold_profile.header rejects non-boolean worker_cpus and emits 0 vs 1.
        base_profile = {
            "boot_fit": dict(fit_layout.CONTRACT),
            "sd_pio": False,
            "chain_sha256": "0" * 63 + "1",
            "owner_seed": 17,
            "entry_image_sha256": "1" * 64,
            "entry_image_size": 4096,
        }
        self.assertIn("#define FES_NANO_WORKER_CPUS 0\n", cold_profile.header(base_profile))
        self.assertIn(
            "#define FES_NANO_WORKER_CPUS 1\n",
            cold_profile.header(dict(base_profile, worker_cpus=True)),
        )
        with self.assertRaises(ValueError):
            cold_profile.header(dict(base_profile, worker_cpus="yes"))


if __name__ == "__main__":
    unittest.main()
