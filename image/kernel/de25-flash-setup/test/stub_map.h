/* SPDX-License-Identifier: GPL-2.0-only */
/* Included before the unchanged driver source in the test build only. */
#include <linux/arm-smccc.h>
#include <linux/firmware/intel/stratix10-svc-client.h>
void fes_stub_smc(const struct arm_smccc_1_2_regs *a, struct arm_smccc_1_2_regs *r);
struct stratix10_svc_chan *fes_stub_request(struct stratix10_svc_client *c, const char *n);
void fes_stub_free(struct stratix10_svc_chan *c);
#define arm_smccc_1_2_smc fes_stub_smc
#define stratix10_svc_request_channel_byname fes_stub_request
#define stratix10_svc_free_channel fes_stub_free
#define FES_READ_MS 500
#define FES_CHANGE_MS 1000
#define FES_FW_RAM_START 0x40000000ULL
#define FES_FW_RAM_END 0x100000000ULL
