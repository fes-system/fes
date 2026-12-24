// SPDX-License-Identifier: GPL-2.0+
/* Stands in for U-Boot's fpga command. */
#include <command.h>
#include <env.h>
#include <linux/string.h>

static int do_fpga(struct cmd_tbl *cmd, int flag, int argc, char *const argv[])
{
	printf("SIM fpga load %s %s %s\n", argv[2], argv[3], argv[4]);
	return env_get("sim_fpga_fails") ? 1 : 0;
}

U_BOOT_CMD(fpga, 5, 1, do_fpga, "simulated", "");
