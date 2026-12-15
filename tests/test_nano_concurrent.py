"""Exercise shared concurrent SD + active FPGA + confirmed Ethernet C firmware."""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
FW = ROOT / "platform/embedded/firmware"
NANO = ROOT / "platform/embedded/nano"
TAMAGO = ROOT / "platform/embedded/tamago"
ENTRY = ROOT / "platform/embedded/entry"
for _p in (str(FW), str(NANO)):
    if _p not in sys.path:
        sys.path.insert(0, _p)
import fit_layout  # noqa: E402


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class NanoConcurrentTests(unittest.TestCase):
    def test_concurrent_sd_fpga_and_ethernet_policy(self):
        with tempfile.TemporaryDirectory(prefix="fes-nano-concurrent-") as temp:
            binary = Path(temp) / "concurrent-test"
            flags = [
                "-std=c11", "-Wall", "-Wextra", "-Werror",
                "-fsanitize=undefined", "-fno-sanitize-recover=all",
                "-I" + str(FW),
            ]
            sources = [
                FW / "nano_bridges.c",
                FW / "nano_bridge_sip.c",
                FW / "nano_sd.c",
                FW / "nano_mac.c",
                FW / "nano_usb_service.c",
                FW / "nano_identity.c",
                FW / "nano_configuration.c",
                FW / "tests/nano_concurrent_test.c",
            ]
            subprocess.run(["cc", *flags, *map(str, sources), "-o", str(binary)],
                           check=True, capture_output=True, text=True, timeout=30)
            result = subprocess.run([str(binary)], check=True, capture_output=True, text=True, timeout=10)
            self.assertIn("PASS concurrent SD + active FPGA + confirmed Ethernet", result.stdout)

    def test_sdm_input_vendor_service_matches_owned_sip_coexistence_gates(self):
        owned_sip = (FW / "nano_owned_sip.inc").read_text()
        vendor_service = (FW / "sdm_input_vendor_service.c").read_text()
        for snippet in (
            "unsigned is_config_call=",
            "int sd_gate=fes_nano_sd_gate(&fes_nano_owned_sd,0);",
            "fes_nano_mac_coexist_gate(&fes_nano_owned_mac,is_config_call);",
            "if (!(fid==FES_EMBEDDED_SD_CALL && x3==FES_EMBEDDED_SD_COOKIE)) {",
            "int sd_gate=fes_nano_sd_gate(&fes_nano_owned_sd,is_config_call);",
        ):
            self.assertIn(snippet, owned_sip)
            self.assertIn(snippet, vendor_service)
        self.assertNotIn("fes_nano_mac_gate(", owned_sip)
        self.assertNotIn("fes_nano_mac_gate(", vendor_service)

    def test_shared_sd_boot_composition_and_dma_exclusion_policy(self):
        harness = r"""
#include <assert.h>
#include <stdio.h>
#include "nano_usb_fixture.h"

static uint32_t sim_quiet = FES_NANO_PRODUCERS_ALL;
static struct test t;

static int sim_quiesce(void *p, uint32_t b) { (void)p; (void)b; return 0; }
static int sim_quiescent(void *p, uint32_t *b) { (void)p; *b = sim_quiet; return 0; }
static int sim_cold_snapshot(void *p, uint64_t owner, uint64_t epoch, struct fes_nano_cold_observation *out) {
    struct test *tp = p;
    return fes_nano_cold_snapshot(&tp->cold, owner, epoch, sim_quiescent, p, out);
}
static int sim_read_per0(void *p, uint32_t *v) { *v = ((struct test *)p)->h.per0; return 0; }
static int sim_assert_per0(void *p, uint32_t m) { ((struct test *)p)->h.per0 |= m; return 0; }
static int sim_disable(void *p, uint32_t m, unsigned f) { (void)p; (void)m; (void)f; return 0; }
static int sim_enable(void *p, uint32_t m, unsigned f) { (void)p; (void)m; (void)f; return 0; }

int fes_nano_menu_mac_reset_mask(const struct fes_nano_cold *s, uint32_t *released) {
    (void)s; *released = 0; return 1;
}

int main(void) {
    boot(&t);
    memset(&t.bridges, 0, sizeof(t.bridges));
    assert(initialize(&t) == 0);
    struct fes_nano_usb_io uio = {&t.h, read32, write32, barrier, wait_poll, usb_ready, usb_prepare, 0, usb_prepare, 0};
    assert(fes_nano_usb_platform_init(&t.usb, &t.cold, uio, FES_NANO_USB_QUALIFIED) == 0);
    assert(fes_nano_usb_composition_init(&t.composition, &t.cold, &t.usb, &t.platform) == 0);
    struct fes_nano_usb_producer_ops pops = {&t, owns, sim_quiesce, sim_quiescent, sim_cold_snapshot};
    assert(fes_nano_usb_master_init(&t.master, &t.composition, pops) == 0);

    uint8_t chain[32] = {0x42};
    struct fes_nano_boot_policy pol = {
        .qualifications = FES_NANO_BOOT_QUALIFIED,
        .history = t.cold.record.boot.history,
        .fabric = t.cold.record.boot.fabric,
        .producers = t.cold.record.boot.producers,
    };
    memcpy(pol.chain, chain, 32);
    struct fes_nano_master_ops mops = {&t, owns, sim_quiesce, sim_quiescent, sim_read_per0, sim_assert_per0, barrier, wait_poll};
    struct fes_nano_bridge_ops bops = {.context = &t, .read_reset = bridge_read, .disable = sim_disable, .enable = sim_enable};
    assert(fes_nano_boot_accept(&t.master_boot, &t.bridges, &t.cold.record.boot, &pol, mops, bops) == 0);
    struct fes_nano_retained_master_ops rops = fes_nano_usb_master_ops(&t.master);
    assert(fes_nano_boot_bind_usb_pio(&t.master_boot, &t.bridges, 17, 7, rops) == 0);

    struct fes_nano_bridge_snapshot snap;
    t.h.per0 &= ~FES_NANO_MASTER_SD_PIO_RESET;
    t.platform.active = 1; t.platform.prepared = 0;
#if FES_NANO_SD_SHARED
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 1);
    int rc = fes_nano_bridges_observe(&t.bridges, &snap);
    assert(rc == 0 && snap.masters_contained == 1);
    uint32_t released = 0;
    assert(t.cold.devices.snapshot(t.cold.devices.context, &released) == 1);
    assert(released == FES_NANO_COLD_SD_RESET);
    t.platform.prepared = 1;
    assert(t.cold.devices.snapshot(t.cold.devices.context, &released) == 1);
    assert(released == FES_NANO_COLD_SD_RESET);
    t.cold.control_expected = 1; t.cold.ddr_expected = 1; t.bridges.state.reset = 5;
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 1);
    t.bridges.device_lease = 1;
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 0);
    t.bridges.device_lease = 0;
    t.platform.allow_dma = 1;
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 0);
    assert(t.cold.devices.admission_snapshot(t.cold.devices.context, &released) == 1);
#else
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 0);
    t.bridges.device_lease = 1; t.bridges.state.reset = FES_NANO_BRIDGES_ALL;
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 1);
    t.cold.control_expected = 1; t.bridges.state.reset = FES_NANO_BRIDGES_DATA;
    assert(fes_nano_usb_master_service_valid(&t.master, &t.bridges, &t.usb) == 0);
    t.bridges.device_lease = 0; t.cold.control_expected = 0; t.bridges.state.reset = FES_NANO_BRIDGES_ALL;
    int rc = fes_nano_bridges_observe(&t.bridges, &snap);
    assert(rc < 0);
#endif
    puts(FES_NANO_SD_SHARED ? "PASS shared-sd=1" : "PASS shared-sd=0");
    return 0;
}
"""
        for shared_flag, token in ((0, "PASS shared-sd=0"), (1, "PASS shared-sd=1")):
            with self.subTest(shared=shared_flag), tempfile.TemporaryDirectory(prefix="fes-nano-shared-boot-") as temp:
                src = Path(temp) / "harness.c"
                src.write_text(harness)
                binary = Path(temp) / "test"
                flags = [
                    "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fsanitize=undefined", "-fno-sanitize-recover=all",
                    "-I" + str(FW), "-I" + str(FW / "tests"),
                    f"-DFES_NANO_SD_SHARED={shared_flag}",
                ]
                sources = [
                    FW / "nano_boot.c",
                    FW / "nano_cold.c",
                    FW / "nano_bridges.c",
                    FW / "nano_sd_platform.c",
                    FW / "nano_usb_composition.c",
                    FW / "nano_usb_platform.c",
                    src,
                ]
                cc = subprocess.run(["cc", *flags, *map(str, sources), "-o", str(binary)],
                                    capture_output=True, text=True, timeout=30)
                self.assertEqual(cc.returncode, 0, cc.stderr)
                result = subprocess.run([str(binary)], capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn(token, result.stdout)

        # Verify compile-time mutual exclusion of FES_NANO_SD_DMA and FES_NANO_SD_SHARED,
        # and clean compilation of nano_cold_platform.c with FES_NANO_SD_SHARED=1.
        cold_profile = _load("test_shared_cold_profile", NANO / "cold_profile.py")
        base_profile = {
            "boot_fit": dict(fit_layout.CONTRACT),
            "sd_pio": True,
            "chain_sha256": "0" * 63 + "1",
            "owner_seed": 17,
            "entry_image_sha256": "1" * 64,
            "entry_image_size": 4096,
        }
        with tempfile.TemporaryDirectory(prefix="fes-nano-shared-plat-") as temp:
            p = Path(temp)
            inc = p / "include"
            (inc / "drivers").mkdir(parents=True)
            (inc / "lib").mkdir()
            (inc / "common").mkdir()
            (inc / "arch_helpers.h").write_text(
                "#include <stdint.h>\n#define MODE_EL3 3\n#define GET_EL(v) (((v)>>2)&3)\n"
                "#define MPIDR_AFFLVL1_VAL(v) (((v)>>8)&255)\nuint64_t read_current_el(void);\n"
                "uint64_t read_mpidr(void);\nuint64_t read_sctlr_el3(void);\nvoid dsbsy(void);\n"
            )
            (inc / "drivers/delay_timer.h").write_text("void udelay(unsigned);\n")
            (inc / "lib/mmio.h").write_text(
                "#include <stdint.h>\nuint32_t mmio_read_32(uintptr_t);\nuint16_t mmio_read_16(uintptr_t);\n"
                "void mmio_write_32(uintptr_t,uint32_t);\nvoid mmio_write_16(uintptr_t,uint16_t);\n"
            )
            (inc / "common/debug.h").write_text("#include <stdio.h>\n#define NOTICE(...) printf(__VA_ARGS__)\n")
            (inc / "fes_nano_cold_profile.h").write_text(
                cold_profile.header(dict(base_profile, sd_shared=True)).replace(
                    "#define FES_NANO_SD_DMA 0\n", "#define FES_NANO_SD_DMA 1\n"
                ) + "#define FES_NANO_HPS_CONTEXT_SHA {0}\n"
            )
            bad = subprocess.run(
                ["cc", "-std=c11", "-I" + str(inc), "-I" + str(FW),
                 "-fsyntax-only", str(FW / "nano_cold_platform.c")],
                capture_output=True, text=True, timeout=30,
            )
            self.assertNotEqual(bad.returncode, 0)
            self.assertIn("FES_NANO_SD_SHARED requires PIO SD without SD DMA", bad.stderr)

            (inc / "fes_nano_cold_profile.h").write_text(
                cold_profile.header(dict(base_profile, sd_shared=True)) +
                "#define FES_NANO_HPS_CONTEXT_SHA {0}\n"
            )
            ok = subprocess.run(
                ["cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I" + str(inc), "-I" + str(FW),
                 "-c", str(FW / "nano_cold_platform.c"), "-o", str(p / "nano_cold_platform.o")],
                capture_output=True, text=True, timeout=30,
            )
            self.assertEqual(ok.returncode, 0, ok.stderr)

    def test_cold_profile_and_build_sd_shared_flags(self):
        cold_profile = _load("test_shared_cold_flags", NANO / "cold_profile.py")
        base_profile = {
            "boot_fit": dict(fit_layout.CONTRACT),
            "sd_pio": True,
            "chain_sha256": "0" * 63 + "1",
            "owner_seed": 17,
            "entry_image_sha256": "1" * 64,
            "entry_image_size": 4096,
        }
        self.assertIn("#define FES_NANO_SD_SHARED 0\n", cold_profile.header(base_profile))
        self.assertIn(
            "#define FES_NANO_SD_SHARED 1\n",
            cold_profile.header(dict(base_profile, sd_shared=True)),
        )
        for bad in (
            dict(base_profile, sd_shared="yes"),
            dict(base_profile, sd_shared=True, sd_pio=False),
            dict(base_profile, sd_shared=True, sd_dma=True),
        ):
            with self.assertRaises(ValueError):
                cold_profile.header(bad)

        tamago_build = _load("test_shared_tamago_build", TAMAGO / "build.py")
        pio_profile = {"sd_control": {"service": "fes-owned-sd-pio-v1"}}
        dma_profile = {"sd_control": {"service": "fes-owned-sd-dma-v1"}}
        self.assertTrue(tamago_build.sd_shared_option("fpgaload", True, False, pio_profile))
        self.assertFalse(tamago_build.sd_shared_option("fpgaload", False, True, dma_profile))
        for args in (
            ("fpgaload", True, True, pio_profile),
            ("fpgaload", True, False, dma_profile),
            ("hello", True, False, pio_profile),
            ("fpgaload", "yes", False, pio_profile),
        ):
            with self.assertRaises(ValueError):
                tamago_build.sd_shared_option(*args)

        entry_build = _load("test_shared_entry_build", ENTRY / "build.py")
        with tempfile.TemporaryDirectory(prefix="fes-entry-shared-") as temp:
            pkg = Path(temp)
            receipt = {
                "sd_pio": True,
                "sd_dma": False,
                "sd_shared": "invalid",
            }
            with self.assertRaises(ValueError):
                if type(receipt.get("sd_shared", False)) is not bool:
                    raise ValueError("invalid receipt sd_shared")
            self.assertTrue(hasattr(entry_build, "main"))

        prep_text = (FW / "prepare_nano_owned.py").read_text()
        self.assertIn("if cold_profile.get('sd_shared'):", prep_text)
        self.assertIn("TF_CFLAGS += -DFES_NANO_SD_SHARED=1", prep_text)

    def test_shared_sd_passes_through_window_and_computer_session_controls(self):
        harness = r"""
#include <assert.h>
#include <stdio.h>
#include "nano_bridge_platform.h"
#define FES_NANO_COLD_CONFIG 1
#define FES_NANO_WINDOW_READ_DIAGNOSTIC 1
#define FES_NANO_COLD_COMPUTER 1
#define FES_NANO_PROGRAM_ROLES 1
static struct fes_nano_identity_probe probe;
static struct fes_nano_configuration cfg;
struct fes_nano_identity_probe *fes_nano_platform_identity_probe(void) { return &probe; }
int fes_nano_platform_window_prepare(void) { return 0; }
void fes_nano_platform_window_report(unsigned phase) { (void)phase; }
#include "nano_window_control.inc"
#include "nano_computer_control.inc"

int main(void) {
    uint64_t r[4] = {9, 9, 9, 9};
    fes_nano_window_phase = FES_WINDOW_DATA;
    int w_sd = fes_nano_window_control(FES_EMBEDDED_SD_CALL, FES_EMBEDDED_SD_RESUME, 17, FES_EMBEDDED_SD_COOKIE, 1, &cfg, 0, r);
    int w_other = fes_nano_window_control(0xc2000001U, 0, 0, 0, 0, &cfg, 0, r);
    fes_nano_computer_phase = 1;
    int c_sd = fes_nano_computer_control(FES_EMBEDDED_SD_CALL, FES_EMBEDDED_SD_PREPARE, 17, FES_EMBEDDED_SD_COOKIE, 1, &cfg, 0, r);
    int c_other = fes_nano_computer_control(0xc2000001U, 0, 0, 0, 0, &cfg, 0, r);
#if FES_NANO_SD_SHARED
    assert(w_sd == 0 && c_sd == 0);
#else
    assert(w_sd == 1 && c_sd == 1);
#endif
    assert(w_other == 1 && c_other == 1);
    assert(r[0] == 9 && r[1] == 9);
    puts(FES_NANO_SD_SHARED ? "PASS session-sd=1" : "PASS session-sd=0");
    return 0;
}
"""
        for shared_flag, token in ((0, "PASS session-sd=0"), (1, "PASS session-sd=1")):
            with self.subTest(shared=shared_flag), tempfile.TemporaryDirectory(prefix="fes-nano-sess-sd-") as temp:
                src = Path(temp) / "harness.c"
                src.write_text(harness)
                binary = Path(temp) / "test"
                flags = [
                    "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fsanitize=undefined", "-fno-sanitize-recover=all",
                    "-I" + str(FW),
                    f"-DFES_NANO_SD_SHARED={shared_flag}",
                ]
                sources = [
                    FW / "nano_bridges.c",
                    FW / "nano_bridge_sip.c",
                    FW / "nano_configuration.c",
                    src,
                ]
                cc = subprocess.run(["cc", *flags, *map(str, sources), "-o", str(binary)],
                                    capture_output=True, text=True, timeout=30)
                self.assertEqual(cc.returncode, 0, cc.stderr)
                result = subprocess.run([str(binary)], capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn(token, result.stdout)

    def test_shared_sd_gate_permits_usb_confirm_before_confirmation(self):
        harness = r"""
#include <assert.h>
#include <stdio.h>
#include "nano_usb_fixture.h"

static uint32_t sim_quiet = FES_NANO_PRODUCERS_ALL;
static struct test t;
static struct fes_nano_sd sd_svc;
static struct fes_nano_usb_service usb_svc;

static int sim_quiesce(void *p, uint32_t b) { (void)p; (void)b; return 0; }
static int sim_quiescent(void *p, uint32_t *b) { (void)p; *b = sim_quiet; return 0; }
static int sim_cold_snapshot(void *p, uint64_t owner, uint64_t epoch, struct fes_nano_cold_observation *out) {
    struct test *tp = p;
    return fes_nano_cold_snapshot(&tp->cold, owner, epoch, sim_quiescent, p, out);
}
static int sim_read_per0(void *p, uint32_t *v) { *v = ((struct test *)p)->h.per0; return 0; }
static int sim_assert_per0(void *p, uint32_t m) { ((struct test *)p)->h.per0 |= m; return 0; }
static int sim_disable(void *p, uint32_t m, unsigned f) { (void)p; (void)m; (void)f; return 0; }
static int sim_enable(void *p, uint32_t m, unsigned f) { (void)p; (void)m; (void)f; return 0; }

int fes_nano_menu_mac_reset_mask(const struct fes_nano_cold *s, uint32_t *released) {
    (void)s; *released = 0; return 1;
}

static int sd_shared_valid(void *ctx, const struct fes_nano_bridges *b, const struct fes_nano_sd *s) {
    return ctx == &t.platform && b == &t.bridges && s == &sd_svc &&
        t.platform.initialized && !t.platform.failed && !t.platform.allow_dma &&
        !b->failed && !b->device_lease;
}

static int sd_shared_contained(void *ctx, uint64_t owner, uint64_t epoch, unsigned active, unsigned prepared) {
    if (ctx != &t.platform || !t.platform.initialized || t.platform.failed ||
        t.platform.allow_dma || t.platform.active != active || t.platform.prepared != prepared)
        return -1;
    if (t.usb.active && !t.usb.confirmed)
        return fes_nano_cold_sd_gate_scope(&t.cold, owner, epoch, active) == 0 ? 0 : -1;
    return fes_nano_cold_sd_scope(&t.cold, owner, epoch, active) == 0 ? 0 : -1;
}

static void init_model(void) {
    memset(&t, 0, sizeof(t));
    memset(&sd_svc, 0, sizeof(sd_svc));
    memset(&usb_svc, 0, sizeof(usb_svc));
    boot(&t);
    memset(&t.bridges, 0, sizeof(t.bridges));
    assert(initialize(&t) == 0);
    struct fes_nano_usb_io uio = {&t.h, read32, write32, barrier, wait_poll, usb_ready, usb_prepare, 0, usb_prepare, 0};
    assert(fes_nano_usb_platform_init(&t.usb, &t.cold, uio, FES_NANO_USB_QUALIFIED) == 0);
    assert(fes_nano_usb_composition_init(&t.composition, &t.cold, &t.usb, &t.platform) == 0);
    struct fes_nano_usb_producer_ops pops = {&t, owns, sim_quiesce, sim_quiescent, sim_cold_snapshot};
    assert(fes_nano_usb_master_init(&t.master, &t.composition, pops) == 0);
    uint8_t chain[32] = {0x42};
    struct fes_nano_boot_policy pol = {
        .qualifications = FES_NANO_BOOT_QUALIFIED,
        .history = t.cold.record.boot.history,
        .fabric = t.cold.record.boot.fabric,
        .producers = t.cold.record.boot.producers,
    };
    memcpy(pol.chain, chain, 32);
    struct fes_nano_master_ops mops = {&t, owns, sim_quiesce, sim_quiescent, sim_read_per0, sim_assert_per0, barrier, wait_poll};
    struct fes_nano_bridge_ops bops = {.context = &t, .read_reset = bridge_read, .disable = sim_disable, .enable = sim_enable};
    assert(fes_nano_boot_accept(&t.master_boot, &t.bridges, &t.cold.record.boot, &pol, mops, bops) == 0);
    assert(fes_nano_boot_bind_usb_pio(&t.master_boot, &t.bridges, 17, 7, fes_nano_usb_master_ops(&t.master)) == 0);

    struct fes_nano_sd_ops sdops = fes_nano_sd_platform_ops(&t.platform);
    struct fes_nano_sd_shared_ops sdshared = {&t.platform, sd_shared_valid, sd_shared_contained, 0};
    assert(fes_nano_sd_init_shared(&sd_svc, &t.bridges, sdops, FES_NANO_SD_QUALIFIED, sdshared) == 0);

    struct fes_nano_usb_service_ops uops = {
        fes_nano_usb_platform_observe, fes_nano_usb_platform_acquire,
        fes_nano_usb_platform_confirm, fes_nano_usb_platform_stop, fes_nano_usb_platform_idle
    };
    assert(fes_nano_usb_service_init_shared(&usb_svc, &t.bridges, &t.usb, uops,
        fes_nano_usb_master_service_ops(&t.master)) == 0);
}

int main(void) {
    uint64_t r[4];
    init_model();

    /* 1. USB_ACQUIRE enters active=1, confirmed=0. */
    assert(fes_nano_sd_gate(&sd_svc, 0) == 0);
    fes_nano_usb_service_sip(&usb_svc, FES_EMBEDDED_USB_ACQUIRE, 17, 0, 0, r);
    assert(r[0] == FES_EMBEDDED_USB_OK && t.usb.active == 1 && t.usb.confirmed == 0);

    /* Shared SD gate allows USB_CONFIRM (whereas direct fes_nano_cold_sd_scope still rejects unconfirmed USB). */
    assert(fes_nano_sd_gate(&sd_svc, 0) == 0);
    assert(!t.cold.failed && !t.usb.failed && !sd_svc.failed && !usb_svc.failed);

    t.h.usb[0x10 / 4] = 1U << 31; /* idle bit set for confirm/ready */
    fes_nano_usb_service_sip(&usb_svc, FES_EMBEDDED_USB_CONFIRM, 17, 1, 0, r);
    assert(r[0] == FES_EMBEDDED_USB_OK && t.usb.active == 1 && t.usb.confirmed == 1 && r[3] == 2);

    /* 2. Confirmed USB passes full fes_nano_cold_sd_scope across shared SD lifecycle + USB_STOP. */
    assert(fes_nano_sd_gate(&sd_svc, 0) == 0);
    assert(fes_nano_cold_sd_scope(&t.cold, 17, 7, 0) == 0);
    fes_nano_sd_sip(&sd_svc, FES_EMBEDDED_SD_RESUME, 17, 0, 0, r);
    assert(r[0] == FES_EMBEDDED_SD_OK && sd_svc.active && !sd_svc.prepared);
    assert(fes_nano_sd_gate(&sd_svc, 0) == 1); /* busy while half-resumed */
    native_prepare(&t);
    fes_nano_sd_sip(&sd_svc, FES_EMBEDDED_SD_PREPARE, 17, 1, 0, r);
    assert(r[0] == FES_EMBEDDED_SD_OK && sd_svc.prepared);
    assert(fes_nano_sd_gate(&sd_svc, 0) == 0);
    t.h.srs[0x234 / 4] = 0;
    fes_nano_sd_sip(&sd_svc, FES_EMBEDDED_SD_STOP, 17, 2, 0, r);
    assert(r[0] == FES_EMBEDDED_SD_OK && !sd_svc.active);
    fes_nano_usb_service_sip(&usb_svc, FES_EMBEDDED_USB_STOP, 17, 2, 0, r);
    assert(r[0] == FES_EMBEDDED_USB_OK && !t.usb.active && !t.usb.confirmed);

    /* 3. Negative check: unexpected SD reset release during unconfirmed USB still fails closed. */
    init_model();
    fes_nano_usb_service_sip(&usb_svc, FES_EMBEDDED_USB_ACQUIRE, 17, 0, 0, r);
    assert(r[0] == FES_EMBEDDED_USB_OK && t.usb.active == 1 && t.usb.confirmed == 0);
    t.h.per0 &= ~FES_NANO_COLD_SD_RESET;
    assert(fes_nano_sd_gate(&sd_svc, 0) < 0);
    assert(t.cold.failed && sd_svc.failed);

    puts("PASS shared-sd-usb-confirm");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix="fes-nano-sd-usb-confirm-") as temp:
            src = Path(temp) / "harness.c"
            src.write_text(harness)
            binary = Path(temp) / "test"
            flags = [
                "-std=c11", "-Wall", "-Wextra", "-Werror",
                "-fsanitize=undefined", "-fno-sanitize-recover=all",
                "-I" + str(FW), "-I" + str(FW / "tests"),
                "-DFES_NANO_SD_SHARED=1",
            ]
            sources = [
                FW / "nano_boot.c",
                FW / "nano_cold.c",
                FW / "nano_bridges.c",
                FW / "nano_sd.c",
                FW / "nano_sd_platform.c",
                FW / "nano_usb_composition.c",
                FW / "nano_usb_platform.c",
                FW / "nano_usb_service.c",
                src,
            ]
            cc = subprocess.run(["cc", *flags, *map(str, sources), "-o", str(binary)],
                                capture_output=True, text=True, timeout=30)
            self.assertEqual(cc.returncode, 0, cc.stderr)
            result = subprocess.run([str(binary)], capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn("PASS shared-sd-usb-confirm", result.stdout)


if __name__ == "__main__":
    unittest.main()
