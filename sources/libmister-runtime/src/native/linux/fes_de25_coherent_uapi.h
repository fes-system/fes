/* SPDX-License-Identifier: GPL-2.0 WITH Linux-syscall-note */
/*
 * fes-de25-coherent user interface.
 *
 * /dev/fes-de25-coherent allocates a single naturally aligned, physically
 * contiguous 256 KiB..2 MiB Normal-WB Inner-Shareable region, maps it on
 * Agilex 5 SMMUv3 StreamID 14 (IOMMU_READ | IOMMU_WRITE | IOMMU_CACHE), and
 * grants fes_coherent_arena (LWH2F 0x10800) access to that exact range.
 */
#ifndef FES_DE25_COHERENT_UAPI_H
#define FES_DE25_COHERENT_UAPI_H

#include <linux/ioctl.h>
#include <linux/types.h>

#define FES_DE25_COHERENT_ABI_VERSION 1U
#define FES_DE25_COHERENT_DEVICE_PATH "/dev/fes-de25-coherent"

struct fes_de25_coherent_alloc {
	__u32 version;
	__u32 reserved;
	__u64 bytes;
	__u64 generation;
};

struct fes_de25_coherent_info {
	__u32 version;
	__u32 stream_id;
	__u64 phys_base;
	__u64 bytes;
	__u64 generation;
	__u32 status;
	__u32 fault;
	__u32 doorbells;
	__u32 reserved;
};

#define FES_DE25_COHERENT_IOC_MAGIC 'C'
#define FES_DE25_COHERENT_IOC_ALLOC \
	_IOW(FES_DE25_COHERENT_IOC_MAGIC, 0x01, struct fes_de25_coherent_alloc)
#define FES_DE25_COHERENT_IOC_INFO \
	_IOR(FES_DE25_COHERENT_IOC_MAGIC, 0x02, struct fes_de25_coherent_info)
#define FES_DE25_COHERENT_IOC_RELEASE \
	_IO(FES_DE25_COHERENT_IOC_MAGIC, 0x03)

#endif /* FES_DE25_COHERENT_UAPI_H */
