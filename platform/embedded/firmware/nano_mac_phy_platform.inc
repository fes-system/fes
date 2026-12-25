/* SPDX-License-Identifier: BSD-3-Clause */
/* The matched MMIO accessor selects the secure system-manager alias for
 * PHYSEL and BOOT_SCRATCH_COLD1 once EL3 translation is active. The clock,
 * reset and MAC blocks use their existing device mappings. */
#include <arch_helpers.h>
#include <lib/mmio.h>
#ifndef FES_NANO_SECURE_MMIO_H
#error Matched_CBL_secure_system_manager_alias_required
#endif
static uint32_t phy_read(uint32_t address) { return mmio_read_32(address); }
static void phy_write(uint32_t address, uint32_t value)
{
    mmio_write_32(address, value);
    dsbsy();
}
static void phy_kick_armed_l4wd0(void)
{
    /* Keep an OS-armed L4WD0 alive during bounded EL3 KSZ9031 training
     * (TRAIN_US = 45s > max 21.47s DW WDT period at 100 MHz). Never touch
     * L4WD0 while held in reset or unarmed. */
    if ((mmio_read_32(0x10d11028U) & 1U) == 0U &&
        mmio_read_32(0x10d002fcU) == 0x44570120U &&
        (mmio_read_32(0x10d00200U) & 1U) != 0U) {
        uint32_t half = 1U << (15U + (mmio_read_32(0x10d00204U) & 15U));
        if (mmio_read_32(0x10d00208U) < half) {
            mmio_write_32(0x10d0020cU, 0x76U);
            dsbsy();
        }
    }
}
static uint64_t phy_us(void)
{
    phy_kick_armed_l4wd0();
    return read_cntpct_el0() / 400U;
}
static int phy_clock_valid(void) { return read_cntfrq_el0() == 400000000U; }
