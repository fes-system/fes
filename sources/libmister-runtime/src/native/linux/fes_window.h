/* SPDX-License-Identifier: GPL-2.0 WITH Linux-syscall-note */
/*
 * fes-window user interface. /dev/fes-window grants page-aligned ranges of
 * the reserved HPS DDR window that fpga2sdram ports read. Each grant is its
 * own file: map it shared, clean what was written before the fabric reads it,
 * and revoke it before that memory belongs to anything else.
 */
#ifndef FES_WINDOW_H
#define FES_WINDOW_H

#include <linux/ioctl.h>
#include <linux/types.h>

/* FES_WINDOW_GRANT on /dev/fes-window. */
struct fes_window_grant {
	__u64 offset;   /* window-relative, page aligned */
	__u64 length;   /* nonzero, page aligned */
	__s32 fd;       /* out: the grant file, close-on-exec */
	__u32 reserved; /* must be 0 */
};

/* Read grants map FPGA-produced data, exclusively of other grants. */
#define FES_WINDOW_READ_NC     1 /* Normal non-cacheable ARM memory */
#define FES_WINDOW_READ_CACHED 2 /* invalidate each span before reading it */
struct fes_window_read_grant {
	__u64 offset;
	__u64 length;
	__s32 fd;
	__u32 mode;
};

/*
 * FES_WINDOW_CLEAN on a grant file: write back height rows of width bytes,
 * stride bytes apart, from the CPU caches to DDR.
 */
struct fes_window_clean {
	__u64 offset;   /* grant-relative byte offset of the first row */
	__u32 width;    /* bytes per row */
	__u32 height;   /* rows */
	__u32 stride;   /* bytes from one row to the next; unused when height is 1 */
	__u32 reserved; /* must be 0 */
};

#define FES_WINDOW_IOC_MAGIC 0xFE
#define FES_WINDOW_GRANT  _IOWR(FES_WINDOW_IOC_MAGIC, 0x01, struct fes_window_grant)
#define FES_WINDOW_CLEAN  _IOW(FES_WINDOW_IOC_MAGIC, 0x02, struct fes_window_clean)
/*
 * FES_WINDOW_REVOKE on a grant file: remove every process's mapping of the
 * grant, write back and invalidate its cached lines, and refuse later maps,
 * faults and cleans. Accesses through an old mapping raise SIGBUS.
 */
#define FES_WINDOW_REVOKE _IO(FES_WINDOW_IOC_MAGIC, 0x03)
#define FES_WINDOW_GRANT_READ _IOWR(FES_WINDOW_IOC_MAGIC, 0x04, struct fes_window_read_grant)
/* On a cached read grant, sync the given rows for CPU reads. Each row is
 * expanded to whole cache lines inside this grant. Use the grant's kernel
 * mapping; userspace supplies offsets only. */
#define FES_WINDOW_INVALIDATE _IOW(FES_WINDOW_IOC_MAGIC, 0x05, struct fes_window_clean)
/*
 * FES_WINDOW_GRANT_RW_NC: writable Normal non-cacheable mapping, exclusive of
 * all other grants, requiring reserved == 0 in struct fes_window_grant.
 */
#define FES_WINDOW_GRANT_RW_NC _IOWR(FES_WINDOW_IOC_MAGIC, 0x06, struct fes_window_grant)

#endif
