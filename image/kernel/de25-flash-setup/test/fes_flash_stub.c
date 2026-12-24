// SPDX-License-Identifier: GPL-2.0-only
/*
 * Stand-in for the service layer, the firmware and the SDM. Test use only.
 * The flash is 16 MiB of the virtual machine's memory that Linux does not use
 * and that the host keeps in a file, so it survives a cut of the power.
 */
#include <linux/delay.h>
#include <linux/err.h>
#include <linux/firmware/intel/stratix10-smc.h>
#include <linux/io.h>
#include <linux/module.h>
#include <linux/sizes.h>
#include "stub_map.h"

static unsigned long flash_at;
module_param(flash_at, ulong, 0444);
/* Cut the power at a point (0..3) inside erase or write number `cut`. */
static int cut, cut_point;
module_param(cut, int, 0644);
module_param(cut_point, int, 0644);
/*
 * fault, for command fcmd (1 open 2 chip select 3 read 4 erase 5 write 6 close)
 * from its number fat on, ftimes times: 1 not taken 2 SDM error 3 no reply
 * 4 short reply 5 success but nothing done 6 one wrong bit written
 */
static int fault, fcmd, fat, ftimes = 1;
module_param(fault, int, 0644);
module_param(fcmd, int, 0644);
module_param(fat, int, 0644);
module_param(ftimes, int, 0644);
/* Seen by the test: the numbers of commands, and broken rules. */
static int n[7], changes, bad, is_open, held;
module_param_array(n, int, NULL, 0644);
module_param(changes, int, 0644);
module_param(bad, int, 0644);
module_param(is_open, int, 0644);
module_param(held, int, 0644);

static u8 *flash;
static struct { bool used, never; unsigned long id; int polls; u32 err, len; } p;
static struct stratix10_svc_client *owner;

struct stratix10_svc_chan *fes_stub_request(struct stratix10_svc_client *c, const char *name)
{
	if (strcmp(name, "rsu") || !c->dev)
		bad++;
	if (owner)
		return ERR_PTR(-EBUSY);
	owner = c;
	held = 1;
	return (void *)&owner;
}
EXPORT_SYMBOL_GPL(fes_stub_request);

void fes_stub_free(struct stratix10_svc_chan *c)
{
	owner = NULL;
	held = 0;
}
EXPORT_SYMBOL_GPL(fes_stub_free);

static void power_cut(void)
{
	struct arm_smccc_res res;

	wmb();
	pr_emerg("STUB: power cut\n");
	arm_smccc_hvc(0x84000008, 0, 0, 0, 0, 0, 0, 0, &res);	/* PSCI SYSTEM_OFF */
	for (;;)
		cpu_relax();
}

static void change(int point)
{
	if (changes == cut && point == cut_point)
		power_cut();
}

static void command(const struct arm_smccc_1_2_regs *a, int cmd, int how)
{
	u32 *payload, i;

	switch (cmd) {
	case 1:
		is_open = 1;
		break;
	case 2:
		if (a->a2 | a->a3 | a->a4)
			bad++;
		break;
	case 3:
		if (a->a2 % SZ_4K || a->a2 >= SZ_16M || a->a4 != SZ_4K)
			bad++;
		else if (how != 5)
			memcpy(phys_to_virt(a->a3), flash + a->a2, SZ_4K);
		p.len = how == 4 ? SZ_2K : SZ_4K;
		break;
	case 4:
		if (a->a2 % SZ_4K || a->a2 >= SZ_16M || a->a3 != 0x400) {
			bad++;
			break;
		}
		changes++;
		if (how == 5)
			break;
		memset(flash + a->a2, 0xff, SZ_2K);
		change(0);
		memset(flash + a->a2, 0xff, SZ_4K);
		change(1);
		break;
	case 5:
		payload = phys_to_virt(a->a2);
		if (a->a3 != 8 + SZ_4K || payload[0] % SZ_4K || payload[0] >= SZ_16M || payload[1] != 0x400) {
			bad++;
			break;
		}
		changes++;
		if (how == 5)
			break;
		/* A flash write can only clear bits. */
		for (i = 0; i < SZ_4K; i++) {
			if (i == SZ_2K)
				change(0);
			flash[payload[0] + i] &= ((u8 *)(payload + 2))[i];
		}
		if (how == 6)
			flash[payload[0] + 100] ^= 4;
		change(1);
		break;
	case 6:
		is_open = 0;
		break;
	}
}

void fes_stub_smc(const struct arm_smccc_1_2_regs *a, struct arm_smccc_1_2_regs *r)
{
	int cmd, how = 0;

	memset(r, 0, sizeof(*r));
	if (irqs_disabled() || in_atomic())
		bad++;
	if (a->a0 == INTEL_SIP_SMC_ASYNC_POLL) {
		if (!p.used || p.never || p.id != a->a1 || ++p.polls < 2) {
			r->a0 = 4;
			return;
		}
		r->a1 = p.err;
		r->a2 = p.len;
		p.used = false;
		return;
	}
	switch (a->a0) {
	case INTEL_SIP_SMC_ASYNC_QSPI_OPEN: cmd = 1; break;
	case INTEL_SIP_SMC_ASYNC_QSPI_SET_CS: cmd = 2; break;
	case INTEL_SIP_SMC_ASYNC_QSPI_READ: cmd = 3; break;
	case INTEL_SIP_SMC_ASYNC_QSPI_ERASE: cmd = 4; break;
	case INTEL_SIP_SMC_ASYNC_QSPI_WRITE: cmd = 5; break;
	case INTEL_SIP_SMC_ASYNC_QSPI_CLOSE: cmd = 6; break;
	default: bad++; r->a0 = 2; return;
	}
	/* One command at a time, and nothing at all after a lost reply. */
	if (p.used || !owner || a->a1 >> 4 != 0xf || cmd > 1 && !is_open)
		bad++;
	n[cmd]++;
	if (fault && fcmd == cmd && n[cmd] >= fat && n[cmd] < fat + ftimes)
		how = fault;
	if (how == 1) {
		r->a0 = 0xfffffffcUL;
		return;
	}
	memset(&p, 0, sizeof(p));
	p.used = true;
	p.id = a->a1;
	if (how == 2)
		p.err = 0x3ff;
	else
		command(a, cmd, how);
	p.never = how == 3;
}
EXPORT_SYMBOL_GPL(fes_stub_smc);

static int __init stub_init(void)
{
	flash = memremap(flash_at, SZ_16M, MEMREMAP_WB);
	return flash ? 0 : -ENOMEM;
}

static void __exit stub_exit(void)
{
	memunmap(flash);
}
module_init(stub_init);
module_exit(stub_exit);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("test stand-in for the DE25 SDM");
