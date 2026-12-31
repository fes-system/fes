/* SPDX-License-Identifier: BSD-3-Clause */
#ifndef FES_NANO_COLD_H
#define FES_NANO_COLD_H
#include "nano_boot.h"

/* Dedicated diagnostic cold/serial profile, not an active-device drain policy.
 * Shared by actual SPL and BL31; no NS initialization API. */
#define FES_NANO_COLD_MAGIC 0x464e4332U
#define FES_NANO_COLD_VERSION 2U
#define FES_NANO_COLD_COOKIE 0x464e433200000002ULL
#define FES_NANO_COLD_FLAGS 15U /* secure entry, matched entry, SD drained, initial CPU parking */
/* CS/R1 register map RC28 Reset_Mgr::stat: STAT[0] sdmcoldrst, STAT[2] sdmlastporrst,
 * STAT[24] debugrst, STAT[25] csdaprst. After a cold reset is complete, RC28
 * preserves only these four sticky bits (cleared only on POR), while warm and
 * watchdog reset bits (STAT[1], STAT[20:16]) and all reserved bits remain 0.
 * These flags are not boot-history proof; the SDM boot kind is independent. */
#define FES_NANO_COLD_CAUSE_ALLOWED 0x03000005U
/* RC28 PER0MODRST: bit7 resets the controller; bit15 resets SDMMC ECC OCP
 * diagnostics. The PIO SPL releases only bit7. Keep unused diagnostics held,
 * independently of proving the controller idle and stopping its card clock. */
#define FES_NANO_COLD_SD_RESET 0x80U
#define FES_NANO_COLD_SD_ECC_RESET 0x8000U
/* Agilex 5 USB0 transactions require both module and packet-RAM/ECC resets
 * released (TRM 814346, 5.7.5.8.4; Terasic USB0_RESET/USB0_OCP_RESET). */
#define FES_NANO_COLD_USB_MODULE_RESET 0x8U
#define FES_NANO_COLD_USB_RAM_RESET 0x800U
#define FES_NANO_COLD_USB_RESET (FES_NANO_COLD_USB_MODULE_RESET | FES_NANO_COLD_USB_RAM_RESET)
#define FES_NANO_COLD_UNUSED (FES_NANO_MASTER_RESET & ~FES_NANO_COLD_SD_RESET)
#define FES_NANO_COLD_SD_BUSY 0xb07U
#define FES_NANO_COLD_POLLS 1000U
#define FES_NANO_COLD_RSTMGR 0x10d11000UL
#define FES_NANO_COLD_PWRMGR 0x10d14000UL
#define FES_NANO_COLD_CPU_CHANNELS 0x1eU
#define FES_NANO_COLD_BOOT_CORE 0xc00U
#define FES_NANO_COLD_SDHCI 0x10808200UL /* Cadence SRS: device base + 0x200 */
enum fes_nano_cold_register {
    FES_COLD_CAUSE, FES_COLD_PER0, FES_COLD_BRG, FES_COLD_CPUS, FES_COLD_RELEASE,
    FES_COLD_SD_STATE, FES_COLD_SD_MODE, FES_COLD_SD_CLOCK, FES_COLD_SD_INT, FES_COLD_SD_SIGNAL,
    FES_COLD_BOOT_KIND,
    FES_COLD_CPU0_POWER, FES_COLD_CPU1_POWER, FES_COLD_CPU2_POWER, FES_COLD_CPU3_POWER,
    FES_COLD_PCH_REQUEST, FES_COLD_PCH_STATUS, FES_COLD_BOOT_CONFIG,
    FES_COLD_REGISTER_COUNT
};
struct fes_nano_cold_io {
    void *context;
    int (*read)(void *, unsigned reg, uint32_t *);
    int (*write)(void *, unsigned reg, uint32_t);
    void (*barrier)(void *);
    void (*wait)(void *);
};
struct fes_nano_cold_sample {
    uint32_t cause, per0, bridge, cpus, release, boot_kind;
    uint32_t power[4], pch_request, pch_status, boot_config;
};
struct fes_nano_cold_record {
    uint32_t magic, version, size, checksum;
    struct fes_nano_boot_record boot;
    struct fes_nano_cold_sample first, last;
    uint32_t core, flags, sd_before, sd_after, sd_mode, sd_clock;
};
/* Local first-failure observations, never part of the sealed handoff record.
 * A stopped stage retains only reads already made by the original policy. */
enum fes_nano_cold_finish_stage {
    FES_COLD_FINISH_NONE, FES_COLD_FINISH_ENTRY, FES_COLD_FINISH_SAMPLE,
    FES_COLD_FINISH_INITIAL, FES_COLD_FINISH_STABLE, FES_COLD_FINISH_SD_RESET,
    FES_COLD_FINISH_MODE_READ, FES_COLD_FINISH_DMA,
    FES_COLD_FINISH_INT, FES_COLD_FINISH_SIGNAL, FES_COLD_FINISH_IDLE_BEFORE,
    FES_COLD_FINISH_CLOCK_READ, FES_COLD_FINISH_CLOCK_STOP,
    FES_COLD_FINISH_IDLE_AFTER, FES_COLD_FINISH_CLOCK_READBACK,
    FES_COLD_FINISH_CLOCK_CHECK, FES_COLD_FINISH_FUNCTION_RESET,
    FES_COLD_FINISH_ALL_RESET, FES_COLD_FINISH_SAMPLE_LAST,
    FES_COLD_FINISH_STABLE_LAST, FES_COLD_FINISH_RESET_CHECK,
    FES_COLD_FINISH_COMPLETE
};
/* Optional compiled USB-PIO composition. Snapshot is trusted cached ownership,
 * never an inference from reset readback. Only USB0 and SD controller bits may
 * be released. usb_contained independently checks the live confirmed USB PIO master.
 * Its USB scope may sample this policy, but must not call cold_owns/sd_scope.
 * Bind once while every device and bridge is held, under the existing SiP lock.
 * No non-secure argument or handoff record carries these callbacks. */
struct fes_nano_cold_device_ops {
    void *context;
    int (*snapshot)(void *, uint32_t *released);
    int (*usb_contained)(void *); /* exactly 1: fresh bus-clock/owner/reset,
                                  * DMA/IRQ disabled and AHB idle; no PHY grant */
    /* Read-only admission view. A mismatch denies CPU_ON without retiring the
     * cold owner or the device composition. */
    int (*admission_snapshot)(void *, uint32_t *released);
};
struct fes_nano_cold {
    struct fes_nano_cold_io io;
    struct fes_nano_cold_record record;
    struct fes_nano_cold_device_ops devices;
    struct fes_nano_cold_sample before;
    uint32_t sd_clock_before, reset_readback;
    /* Authorized non-primary worker CPUs released after cold-boot proof.
     * Mutated only under the BL31 platform lock for validated targets. */
    uint32_t worker_cpu_mask;
    uint8_t attempted, valid, failed;
    /* Secure read-only control transaction only. The trusted raw driver arms
     * the expected mask before its write, then owns() verifies the readback.
     * No non-secure operation can supply this field or open a data path. */
    uint8_t control_expected;
    /* Private bounded DDR diagnostic only. The raw driver arms this exact
     * F2SDRAM0 bit while control is open; no SiP caller can supply it. */
    uint8_t ddr_expected;
    /* Private PR_SHELL / STANDARD coherent arena extension only. Arms
     * FPGA2SOC (bit 2) alongside F2SDRAM0 (bit 3) while control is open. */
    uint8_t coherent_expected;
    uint8_t devices_attempted, devices_bound;
    uint8_t finish_stage;
};
uint32_t fes_nano_cold_checksum(const struct fes_nano_cold_record *);
int fes_nano_cold_begin(struct fes_nano_cold *, struct fes_nano_cold_io,
                         const uint8_t chain[32], uint64_t owner, uint64_t epoch, unsigned core);
int fes_nano_cold_finish(struct fes_nano_cold *, unsigned entry_verified,
                          struct fes_nano_cold_record *);
int fes_nano_cold_consume(struct fes_nano_cold *, const struct fes_nano_cold_record *,
                           struct fes_nano_cold_io, const uint8_t chain[32], uint64_t owner);
int fes_nano_cold_owns(void *, uint64_t owner, uint64_t epoch);
int fes_nano_cold_allow_worker_cpu(struct fes_nano_cold *,uint64_t owner,uint64_t epoch,unsigned cpu);
int fes_nano_cold_worker_cpu_authorized(const struct fes_nano_cold *, unsigned cpu);
#if defined(FES_NANO_WORKER_CPUS) && FES_NANO_WORKER_CPUS
int fes_nano_platform_worker_cpu_on_admit(uint64_t target_mpidr);
int fes_nano_platform_worker_cpu_authorized(uint64_t target_mpidr);
int fes_nano_platform_worker_cpu_self_authorized(void);
#endif
/* Trusted shared-master observation only. Sample the independent producer
 * bitmap between fresh cold samples, before the live USB containment audit.
 * The callback must be bounded/read-only; no NS argument supplies it. Publish
 * bits only after the final scope succeeds. Does not stop/reset any producer. */
struct fes_nano_cold_observation {uint32_t bridge,per0,producers;};
int fes_nano_cold_snapshot(struct fes_nano_cold *,uint64_t owner,uint64_t epoch,
    int (*sample_producers)(void *,uint32_t *),void *context,struct fes_nano_cold_observation *);
int fes_nano_cold_bind_devices(struct fes_nano_cold *, uint64_t owner, uint64_t epoch,
                               struct fes_nano_cold_device_ops);
int fes_nano_cold_control_target(struct fes_nano_cold *, uint64_t owner,
                                  uint64_t epoch, unsigned control_open);
int fes_nano_cold_ddr_target(struct fes_nano_cold *,uint64_t owner,uint64_t epoch);
int fes_nano_cold_ddr_close_target(struct fes_nano_cold *,uint64_t owner,uint64_t epoch);
int fes_nano_cold_coherent_target(struct fes_nano_cold *,uint64_t owner,uint64_t epoch);
int fes_nano_cold_coherent_close_target(struct fes_nano_cold *,uint64_t owner,uint64_t epoch);
/* Trusted SD platform only: validate the original boot with exactly SD's
 * controller reset released when active=1. This never grants bridge access
 * or grants a released SD controller to cold_owns. A separately compiled,
 * bound USB-PIO policy may keep its confirmed USB controller running. */
int fes_nano_cold_sd_scope(struct fes_nano_cold *, uint64_t owner,
                           uint64_t epoch, unsigned active);
/* Shared SD gate check during an active, not-yet-confirmed USB lease.
 * Validates the same boot/CPU/bridge/PER0 reset state without requiring
 * USB confirmation; callers still run usb_gate before non-USB SMCs. */
int fes_nano_cold_sd_gate_scope(struct fes_nano_cold *, uint64_t owner,
                                uint64_t epoch, unsigned active);
/* Default USB-only PIO lease: SD and all bridges stay held. With an explicit
 * bound composition, sample exactly its cached SD/USB and existing bridge
 * targets. This function does not recursively audit USB or enable a bridge. */
int fes_nano_cold_usb_scope(struct fes_nano_cold *, uint64_t owner,
                            uint64_t epoch, unsigned active);
/* Trusted read-only USB containment body, enclosed by the same paired cold
 * samples and private target checks as usb_scope(active=1). No scope cache,
 * mutation, reset release or readiness grant. Zero means body success. */
int fes_nano_cold_usb_check(struct fes_nano_cold *,uint64_t owner,uint64_t epoch,
                           int (*observe)(void *),void *context);
/* USB driver's post-reset readback only. Check the inactive hardware target
 * before it releases its cached reservation. Does not grant cold_owns access
 * or claim that all producers/bridges have stopped. */
int fes_nano_cold_usb_stopped(struct fes_nano_cold *,uint64_t owner,uint64_t epoch);
int fes_nano_cold_quiesce(void *, uint32_t producers);
int fes_nano_cold_quiescent(void *, uint32_t *producers);
/* Strong implementation lives beside the cold profile's PSCI CPU_ON frontend.
 * Linking an observer alone must not supply secondary-release authority. */
int fes_nano_cold_cpu_release_locked(void);
/* Selected matched MENU supplier, only the current authenticated MAC0 reset pair. */
int fes_nano_menu_mac_reset_mask(const struct fes_nano_cold *,uint32_t *released);
int fes_nano_menu_mac_source_safe(void);
#endif
