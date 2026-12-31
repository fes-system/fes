// SPDX-License-Identifier: GPL-2.0
/*
 * fes_de25_coherent — DE25-Nano Tier B coherent arena driver (ADR 0020 Phase 4).
 *
 * Attaches a synthetic platform_device to Agilex 5's arm,smmu-v3 using
 * StreamID 14 (FES_DE25_COHERENT_ARENA_SMMU_STREAM_ID) via iommu_fwspec_init()
 * BEFORE platform_device_add(), avoiding any DT overlay modification that
 * de25_dma_owner would reject.
 */
#include <linux/anon_inodes.h>
#include <linux/delay.h>
#include <linux/dma-mapping.h>
#include <linux/file.h>
#include <linux/fs.h>
#include <linux/io.h>
#include <linux/iommu.h>
#include <linux/miscdevice.h>
#include <linux/mm.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/of.h>
#include <linux/platform_device.h>
#include <linux/slab.h>
#include <linux/uaccess.h>

#include "fes_de25_coherent_uapi.h"
#include "generated/fes_de25_coherent_arena.h"

#ifndef FES_DE25_COHERENT_VERSION
#define FES_DE25_COHERENT_VERSION "dev"
#endif

#define LWH2F_BASE 0x20000000ULL
#define DRAIN_TIMEOUT_MS 250U

/* Safe non-secure Agilex 5 peripheral ranges (never map noc_fw_tcu 0x10d21400). */
#define AGILEX5_RSTMGR_BASE 0x10d11000ULL
#define AGILEX5_RSTMGR_SPAN 0x40U
#define AGILEX5_RSTMGR_HDSKEN_OFF 0x10U
#define AGILEX5_RSTMGR_HDSKREQ_OFF 0x14U
#define AGILEX5_RSTMGR_HDSKACK_OFF 0x18U
#define AGILEX5_RSTMGR_BRGMODRST_OFF 0x2cU
#define AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC BIT(2)
#define AGILEX5_RSTMGR_HDSK_FPGAHS BIT(2)
#define AGILEX5_RSTMGR_HDSK_F2S_FLUSH BIT(12)

#define AGILEX5_SYSMGR_BASE 0x10d12000ULL
#define AGILEX5_SYSMGR_SPAN 0x240U
#define AGILEX5_SYSMGR_FPGA2SOC_CTRL_OFF 0xd8U
#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF 0x14cU
#define AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN BIT(0)
#define AGILEX5_SYSMGR_MPFE_CONFIG_OFF 0x228U
#define AGILEX5_SYSMGR_MPFE_STATUS_OFF 0x22cU
#define AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL BIT(0)

#define AGILEX5_SMMU_BASE 0x16000000ULL
#define AGILEX5_SMMU_SPAN 0x10100U
#define AGILEX5_SMMU_CR0_OFF 0x20U
#define AGILEX5_SMMU_GERROR_OFF 0x60U
#define AGILEX5_SMMU_GERRORN_OFF 0x64U
#define AGILEX5_SMMU_EVTQ_PROD_OFF 0x100a8U
#define AGILEX5_SMMU_EVTQ_CONS_OFF 0x100acU

/* Agilex 5 non-secure DRAM Bank 0 above BL31's reserved first 1 MiB. */
#define AGILEX5_DRAM_NS_MIN 0x80100000ULL
#define AGILEX5_DRAM_NS_LIMIT 0x100000000ULL

struct fes_coherent_grant {
	struct page *pages;
	unsigned int order;
	phys_addr_t phys;
	size_t bytes;
	u64 generation;
	atomic_t mmap_count;
	bool mapped;
	bool granted;
	bool poisoned;
};

struct fes_coherent_dev {
	struct mutex lock;
	struct platform_device *pdev;
	struct iommu_domain *domain;
	void __iomem *regs;
	struct fes_coherent_grant *active;
};

static struct fes_coherent_dev g_dev;

static u32 coh_read(u32 off)
{
	return readl(g_dev.regs + off);
}

static void coh_write(u32 off, u32 val)
{
	writel(val, g_dev.regs + off);
}

static bool valid_span(u64 bytes)
{
	return bytes >= FES_DE25_COHERENT_ARENA_MIN_SPAN &&
	       bytes <= FES_DE25_COHERENT_ARENA_MAX_SPAN &&
	       (bytes & (bytes - 1ULL)) == 0ULL;
}

static int wait_for_held_and_drained(void)
{
	const u32 idle_ready = FES_DE25_COHERENT_ARENA_STATUS_HELD |
			       FES_DE25_COHERENT_ARENA_STATUS_DRAINED;
	unsigned int elapsed = 0;

	while (elapsed <= DRAIN_TIMEOUT_MS) {
		u32 status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);

		if ((status & idle_ready) == idle_ready)
			return 0;
		usleep_range(1000, 1500);
		elapsed++;
	}
	return -ETIMEDOUT;
}

static int wait_for_clear_confirmed(void)
{
	const u32 busy_or_fault = FES_DE25_COHERENT_ARENA_STATUS_GRANTED |
				  FES_DE25_COHERENT_ARENA_STATUS_FAULT;
	unsigned int elapsed = 0;

	udelay(2);
	while (elapsed <= DRAIN_TIMEOUT_MS) {
		u32 status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
		u32 fault = coh_read(FES_DE25_COHERENT_ARENA_FAULT_OFFSET);

		if (!(status & busy_or_fault) && fault == 0)
			return 0;
		usleep_range(1000, 1500);
		elapsed++;
	}
	return -EIO;
}

/*
 * Requires g_dev.lock held. Returns 0 only after the controller has confirmed
 * grant and sticky faults cleared, allowing safe IOMMU unmap and page free.
 * On failure, marks the grant poisoned and retains g_dev.active, IOMMU mapping,
 * and backing pages permanently quarantined so DMA can never hit freed memory.
 */
static void log_agilex5_f2s_state(const char *tag, phys_addr_t phys, size_t bytes,
				  u32 coh_status, u32 coh_fault, u32 doorbells)
{
	void __iomem *rst = ioremap(AGILEX5_RSTMGR_BASE, AGILEX5_RSTMGR_SPAN);
	void __iomem *sys = ioremap(AGILEX5_SYSMGR_BASE, AGILEX5_SYSMGR_SPAN);
	void __iomem *smmu = ioremap(AGILEX5_SMMU_BASE, AGILEX5_SMMU_SPAN);
	u32 brgmodrst = 0, hdsken = 0, hdskreq = 0, hdskack = 0;
	u32 f2s_ctrl = 0, fpga2soc_ctrl = 0, mpfe_cfg = 0, mpfe_status = 0;
	u32 smmu_cr0 = 0, gerror = 0, gerrorn = 0, evtq_prod = 0, evtq_cons = 0;

	if (rst) {
		brgmodrst = readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
		hdsken = readl(rst + AGILEX5_RSTMGR_HDSKEN_OFF);
		hdskreq = readl(rst + AGILEX5_RSTMGR_HDSKREQ_OFF);
		hdskack = readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF);
		iounmap(rst);
	}
	if (sys) {
		fpga2soc_ctrl = readl(sys + AGILEX5_SYSMGR_FPGA2SOC_CTRL_OFF);
		f2s_ctrl = readl(sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF);
		mpfe_cfg = readl(sys + AGILEX5_SYSMGR_MPFE_CONFIG_OFF);
		mpfe_status = readl(sys + AGILEX5_SYSMGR_MPFE_STATUS_OFF);
		iounmap(sys);
	}
	if (smmu) {
		smmu_cr0 = readl(smmu + AGILEX5_SMMU_CR0_OFF);
		gerror = readl(smmu + AGILEX5_SMMU_GERROR_OFF);
		gerrorn = readl(smmu + AGILEX5_SMMU_GERRORN_OFF);
		evtq_prod = readl(smmu + AGILEX5_SMMU_EVTQ_PROD_OFF);
		evtq_cons = readl(smmu + AGILEX5_SMMU_EVTQ_CONS_OFF);
		iounmap(smmu);
	}
	pr_info("fes_de25_coherent: %s phys=%pa bytes=%zu status=0x%08x fault=0x%08x doorbells=%u brgmodrst=0x%08x hdsken=0x%08x hdskreq=0x%08x hdskack=0x%08x f2s_ctrl=0x%08x fpga2soc_ctrl=0x%08x mpfe_cfg=0x%08x mpfe_status=0x%08x smmu_cr0=0x%08x gerror=0x%08x/%08x evtq=0x%08x/0x%08x\n",
		tag, &phys, bytes, coh_status, coh_fault, doorbells,
		brgmodrst, hdsken, hdskreq, hdskack, f2s_ctrl, fpga2soc_ctrl,
		mpfe_cfg, mpfe_status, smmu_cr0, gerror, gerrorn, evtq_prod, evtq_cons);
}

/*
 * Requires g_dev.lock held and fes_de25_coherent_arena confirmed HELD|DRAINED.
 * Cold boot from MENU leaves SYSMGR.MPFE_CONFIG[f2soc_intfcsel] = 0; per
 * Altera Advisory 353497 / Bug ID 14025769411 it must be set to 1 while
 * RSTMGR.BRGMODRST[fpga2soc] is asserted before releasing fpga2soc reset.
 */
static int ensure_agilex5_f2soc_ready(void)
{
	void __iomem *rst = ioremap(AGILEX5_RSTMGR_BASE, AGILEX5_RSTMGR_SPAN);
	void __iomem *sys = ioremap(AGILEX5_SYSMGR_BASE, AGILEX5_SYSMGR_SPAN);
	u32 mpfe_before, mpfe_after, brg_before, brg_after, f2s_before, fpga2soc_before;
	u32 mpfe_status;
	unsigned int i;
	int ret = 0;

	if (!rst || !sys) {
		if (rst)
			iounmap(rst);
		if (sys)
			iounmap(sys);
		return -ENOMEM;
	}

	mpfe_before = readl(sys + AGILEX5_SYSMGR_MPFE_CONFIG_OFF);
	brg_before = readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
	f2s_before = readl(sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF);
	fpga2soc_before = readl(sys + AGILEX5_SYSMGR_FPGA2SOC_CTRL_OFF);

	if ((mpfe_before & AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL) &&
	    !(brg_before & AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC) &&
	    (f2s_before & AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN)) {
		iounmap(sys);
		iounmap(rst);
		return 0;
	}

	/* 1. If fpga2soc is out of reset, flush and assert reset first. */
	if (!(brg_before & AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC)) {
		writel(f2s_before & ~AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN,
		       sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF);
		writel(readl(rst + AGILEX5_RSTMGR_HDSKEN_OFF) |
			       AGILEX5_RSTMGR_HDSK_FPGAHS | AGILEX5_RSTMGR_HDSK_F2S_FLUSH,
		       rst + AGILEX5_RSTMGR_HDSKEN_OFF);
		writel(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) | AGILEX5_RSTMGR_HDSK_FPGAHS,
		       rst + AGILEX5_RSTMGR_HDSKACK_OFF);
		writel(readl(rst + AGILEX5_RSTMGR_HDSKREQ_OFF) | AGILEX5_RSTMGR_HDSK_FPGAHS,
		       rst + AGILEX5_RSTMGR_HDSKREQ_OFF);
		for (i = 0; i < 1000; i++) {
			if (readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) & AGILEX5_RSTMGR_HDSK_FPGAHS)
				break;
			usleep_range(50, 100);
		}
		writel(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) | AGILEX5_RSTMGR_HDSK_F2S_FLUSH,
		       rst + AGILEX5_RSTMGR_HDSKACK_OFF);
		writel(readl(rst + AGILEX5_RSTMGR_HDSKREQ_OFF) | AGILEX5_RSTMGR_HDSK_F2S_FLUSH,
		       rst + AGILEX5_RSTMGR_HDSKREQ_OFF);
		for (i = 0; i < 1000; i++) {
			if (readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) & AGILEX5_RSTMGR_HDSK_F2S_FLUSH)
				break;
			usleep_range(50, 100);
		}
		writel(readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF) | AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC,
		       rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
		(void)readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
		udelay(10);
	}

	/* 2. Set mpfe_config[f2soc_intfcsel] = 1 while fpga2soc is in reset. */
	writel(mpfe_before | AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL,
	       sys + AGILEX5_SYSMGR_MPFE_CONFIG_OFF);
	mpfe_after = readl(sys + AGILEX5_SYSMGR_MPFE_CONFIG_OFF);
	udelay(10);

	/* 3. Deassert fpga2soc reset and complete release handshake. */
	writel(readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF) & ~AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC,
	       rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
	writel(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) | AGILEX5_RSTMGR_HDSK_FPGAHS,
	       rst + AGILEX5_RSTMGR_HDSKACK_OFF);
	writel(readl(rst + AGILEX5_RSTMGR_HDSKREQ_OFF) & ~AGILEX5_RSTMGR_HDSK_FPGAHS,
	       rst + AGILEX5_RSTMGR_HDSKREQ_OFF);
	for (i = 0; i < 1000; i++) {
		if (!(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) & AGILEX5_RSTMGR_HDSK_FPGAHS))
			break;
		usleep_range(50, 100);
	}
	writel(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) | AGILEX5_RSTMGR_HDSK_F2S_FLUSH,
	       rst + AGILEX5_RSTMGR_HDSKACK_OFF);
	writel(readl(rst + AGILEX5_RSTMGR_HDSKREQ_OFF) & ~AGILEX5_RSTMGR_HDSK_F2S_FLUSH,
	       rst + AGILEX5_RSTMGR_HDSKREQ_OFF);
	for (i = 0; i < 1000; i++) {
		if (!(readl(rst + AGILEX5_RSTMGR_HDSKACK_OFF) & AGILEX5_RSTMGR_HDSK_F2S_FLUSH))
			break;
		usleep_range(50, 100);
	}
	writel(readl(sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF) | AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_EN,
	       sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF);
	brg_after = readl(rst + AGILEX5_RSTMGR_BRGMODRST_OFF);
	mpfe_status = readl(sys + AGILEX5_SYSMGR_MPFE_STATUS_OFF);

	pr_info("fes_de25_coherent: f2soc_ready mpfe_cfg=0x%08x->0x%08x mpfe_status=0x%08x brgmodrst=0x%08x->0x%08x f2s_ctrl=0x%08x->0x%08x fpga2soc_ctrl=0x%08x->0x%08x\n",
		mpfe_before, mpfe_after, mpfe_status, brg_before, brg_after,
		f2s_before, readl(sys + AGILEX5_SYSMGR_F2S_BRIDGE_CTRL_OFF),
		fpga2soc_before, readl(sys + AGILEX5_SYSMGR_FPGA2SOC_CTRL_OFF));

	if (!(mpfe_after & AGILEX5_SYSMGR_MPFE_CONFIG_F2SOC_INTFCSEL) ||
	    (brg_after & AGILEX5_RSTMGR_BRGMODRST_FPGA2SOC))
		ret = -EIO;

	iounmap(sys);
	iounmap(rst);
	return ret;
}

static int revoke_grant_locked(struct fes_coherent_grant *grant)
{
	if (grant->poisoned)
		return -EIO;

	if (grant->granted) {
		int err = wait_for_held_and_drained();
		u32 status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
		u32 fault = coh_read(FES_DE25_COHERENT_ARENA_FAULT_OFFSET);
		u32 doorbells = coh_read(FES_DE25_COHERENT_ARENA_DOORBELL_COUNT_OFFSET);

		log_agilex5_f2s_state("revoke", grant->phys, grant->bytes,
				      status, fault, doorbells);
		if (err) {
			pr_err("fes_de25_coherent: refusing clear while not held+drained (status=0x%08x err=%d); quarantining backing pages\n",
			       status, err);
			grant->poisoned = true;
			g_dev.active = grant;
			return -EBUSY;
		}
		coh_write(FES_DE25_COHERENT_ARENA_COMMAND_OFFSET,
			  FES_DE25_COHERENT_ARENA_COMMAND_CLEAR);
		wmb();
		err = wait_for_clear_confirmed();
		if (err) {
			u32 status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
			u32 fault = coh_read(FES_DE25_COHERENT_ARENA_FAULT_OFFSET);

			pr_err("fes_de25_coherent: clear not confirmed (status=0x%08x fault=0x%08x err=%d); quarantining backing pages\n",
			       status, fault, err);
			grant->poisoned = true;
			g_dev.active = grant;
			return -EIO;
		}
		grant->granted = false;
	}
	if (grant->mapped) {
		iommu_unmap(g_dev.domain, grant->phys, grant->bytes);
		grant->mapped = false;
	}
	if (grant->pages) {
		memzero_explicit(page_address(grant->pages), grant->bytes);
		__free_pages(grant->pages, grant->order);
		grant->pages = NULL;
	}
	if (g_dev.active == grant)
		g_dev.active = NULL;
	return 0;
}

static void grant_vma_open(struct vm_area_struct *vma)
{
	struct fes_coherent_grant *grant = vma->vm_private_data;

	if (grant)
		atomic_inc(&grant->mmap_count);
}

static void grant_vma_close(struct vm_area_struct *vma)
{
	struct fes_coherent_grant *grant = vma->vm_private_data;

	if (grant)
		atomic_dec(&grant->mmap_count);
}

static const struct vm_operations_struct grant_vm_ops = {
	.open = grant_vma_open,
	.close = grant_vma_close,
};

static int grant_mmap(struct file *file, struct vm_area_struct *vma)
{
	struct fes_coherent_grant *grant = file->private_data;
	unsigned long size = vma->vm_end - vma->vm_start;
	int ret;

	if (!grant)
		return -ENODEV;
	if (vma->vm_flags & VM_EXEC)
		return -EACCES;
	if (vma->vm_pgoff != 0 || size != grant->bytes)
		return -EINVAL;

	mutex_lock(&g_dev.lock);
	if (g_dev.active != grant || !grant->granted || grant->poisoned || !grant->pages) {
		mutex_unlock(&g_dev.lock);
		return -ENODEV;
	}

	/* Never allow executable mappings of coherent DMA buffers. */
	vm_flags_clear(vma, VM_MAYEXEC);
	/* Keep default cached Normal-WB ISH vma->vm_page_prot to match SMMU IOMMU_CACHE. */
	ret = remap_pfn_range(vma, vma->vm_start,
			      page_to_pfn(grant->pages), size,
			      vma->vm_page_prot);
	if (!ret) {
		vma->vm_private_data = grant;
		vma->vm_ops = &grant_vm_ops;
		atomic_inc(&grant->mmap_count);
	}
	mutex_unlock(&g_dev.lock);
	return ret;
}

static long grant_ioctl(struct file *file, unsigned int cmd, unsigned long arg)
{
	struct fes_coherent_grant *grant = file->private_data;
	struct fes_de25_coherent_info info;

	if (cmd == FES_DE25_COHERENT_IOC_RELEASE) {
		int ret;

		mutex_lock(&g_dev.lock);
		if (!grant || g_dev.active != grant) {
			mutex_unlock(&g_dev.lock);
			return -ENODEV;
		}
		if (atomic_read(&grant->mmap_count) > 0) {
			mutex_unlock(&g_dev.lock);
			return -EBUSY;
		}
		ret = revoke_grant_locked(grant);
		mutex_unlock(&g_dev.lock);
		return ret;
	}
	if (cmd != FES_DE25_COHERENT_IOC_INFO)
		return -ENOTTY;

	mutex_lock(&g_dev.lock);
	if (!grant || g_dev.active != grant) {
		mutex_unlock(&g_dev.lock);
		return -ENODEV;
	}
	memset(&info, 0, sizeof(info));
	info.version = FES_DE25_COHERENT_ABI_VERSION;
	info.stream_id = FES_DE25_COHERENT_ARENA_SMMU_STREAM_ID;
	info.phys_base = (u64)grant->phys;
	info.bytes = (u64)grant->bytes;
	info.generation = grant->generation;
	info.status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
	info.fault = coh_read(FES_DE25_COHERENT_ARENA_FAULT_OFFSET);
	info.doorbells = coh_read(FES_DE25_COHERENT_ARENA_DOORBELL_COUNT_OFFSET);
	mutex_unlock(&g_dev.lock);

	if (copy_to_user((void __user *)arg, &info, sizeof(info)))
		return -EFAULT;
	return 0;
}

static int grant_release(struct inode *inode, struct file *file)
{
	struct fes_coherent_grant *grant = file->private_data;

	mutex_lock(&g_dev.lock);
	if (grant) {
		int ret = revoke_grant_locked(grant);

		if (ret == 0 && !grant->poisoned)
			kfree(grant);
	}
	mutex_unlock(&g_dev.lock);
	return 0;
}

static const struct file_operations grant_fops = {
	.owner = THIS_MODULE,
	.mmap = grant_mmap,
	.unlocked_ioctl = grant_ioctl,
	.release = grant_release,
};

static long dev_ioctl(struct file *file, unsigned int cmd, unsigned long arg)
{
	struct fes_de25_coherent_alloc req;
	struct fes_coherent_grant *grant;
	u32 id, ver, status;
	int ret, fd;

	if (cmd != FES_DE25_COHERENT_IOC_ALLOC)
		return -ENOTTY;
	if (copy_from_user(&req, (void __user *)arg, sizeof(req)))
		return -EFAULT;
	if (req.version != FES_DE25_COHERENT_ABI_VERSION || req.reserved != 0 ||
	    !valid_span(req.bytes) || req.generation == 0)
		return -EINVAL;

	mutex_lock(&g_dev.lock);
	if (g_dev.active) {
		ret = -EBUSY;
		goto out_unlock;
	}

	id = coh_read(FES_DE25_COHERENT_ARENA_ID_OFFSET);
	ver = coh_read(FES_DE25_COHERENT_ARENA_VERSION_OFFSET);
	if (id != FES_DE25_COHERENT_ARENA_IDENTITY ||
	    ver != FES_DE25_COHERENT_ARENA_VERSION) {
		ret = -ENODEV;
		goto out_unlock;
	}

	status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
	if (status & FES_DE25_COHERENT_ARENA_STATUS_FAULT) {
		ret = -EIO;
		goto out_unlock;
	}
	if (!(status & FES_DE25_COHERENT_ARENA_STATUS_HELD) ||
	    !(status & FES_DE25_COHERENT_ARENA_STATUS_DRAINED)) {
		ret = -EBUSY;
		goto out_unlock;
	}

	ret = ensure_agilex5_f2soc_ready();
	if (ret)
		goto out_unlock;

	grant = kzalloc(sizeof(*grant), GFP_KERNEL);
	if (!grant) {
		ret = -ENOMEM;
		goto out_unlock;
	}
	grant->bytes = (size_t)req.bytes;
	grant->order = get_order(grant->bytes);
	grant->generation = req.generation;
	atomic_set(&grant->mmap_count, 0);
	/* Buddy allocator order-N allocations are naturally aligned to 2^N pages. */
	grant->pages = alloc_pages(GFP_KERNEL | GFP_DMA32 | __GFP_ZERO, grant->order);
	if (!grant->pages) {
		kfree(grant);
		ret = -ENOMEM;
		goto out_unlock;
	}
	grant->phys = page_to_phys(grant->pages);
	if ((grant->phys & (grant->bytes - 1ULL)) != 0 ||
	    (u64)grant->phys < AGILEX5_DRAM_NS_MIN ||
	    (u64)grant->phys + (u64)grant->bytes > AGILEX5_DRAM_NS_LIMIT) {
		__free_pages(grant->pages, grant->order);
		kfree(grant);
		ret = -ERANGE;
		goto out_unlock;
	}

	ret = iommu_map(g_dev.domain, grant->phys, grant->phys, grant->bytes,
			IOMMU_READ | IOMMU_WRITE | IOMMU_CACHE, GFP_KERNEL);
	if (ret) {
		__free_pages(grant->pages, grant->order);
		kfree(grant);
		goto out_unlock;
	}
	grant->mapped = true;

	coh_write(FES_DE25_COHERENT_ARENA_GRANT_LO_OFFSET, (u32)(grant->phys & 0xffffffffULL));
	coh_write(FES_DE25_COHERENT_ARENA_GRANT_HI_OFFSET, 0);
	coh_write(FES_DE25_COHERENT_ARENA_GRANT_SPAN_OFFSET, (u32)grant->bytes);
	coh_write(FES_DE25_COHERENT_ARENA_GENERATION_LO_OFFSET, (u32)(grant->generation & 0xffffffffULL));
	coh_write(FES_DE25_COHERENT_ARENA_GENERATION_HI_OFFSET, (u32)(grant->generation >> 32));
	wmb();
	coh_write(FES_DE25_COHERENT_ARENA_COMMAND_OFFSET,
		  FES_DE25_COHERENT_ARENA_COMMAND_GRANT);
	wmb();

	status = coh_read(FES_DE25_COHERENT_ARENA_STATUS_OFFSET);
	if (!(status & FES_DE25_COHERENT_ARENA_STATUS_GRANTED) ||
	    (status & FES_DE25_COHERENT_ARENA_STATUS_FAULT)) {
		if (revoke_grant_locked(grant) == 0 && !grant->poisoned)
			kfree(grant);
		ret = -EIO;
		goto out_unlock;
	}
	grant->granted = true;
	g_dev.active = grant;
	log_agilex5_f2s_state("alloc", grant->phys, grant->bytes,
			      status,
			      coh_read(FES_DE25_COHERENT_ARENA_FAULT_OFFSET),
			      coh_read(FES_DE25_COHERENT_ARENA_DOORBELL_COUNT_OFFSET));

	fd = anon_inode_getfd("fes-de25-coherent-grant", &grant_fops,
			      grant, O_RDWR | O_CLOEXEC);
	if (fd < 0) {
		if (revoke_grant_locked(grant) == 0 && !grant->poisoned)
			kfree(grant);
		ret = fd;
		goto out_unlock;
	}
	mutex_unlock(&g_dev.lock);
	return fd;

out_unlock:
	mutex_unlock(&g_dev.lock);
	return ret;
}

static const struct file_operations dev_fops = {
	.owner = THIS_MODULE,
	.unlocked_ioctl = dev_ioctl,
};

static struct miscdevice coherent_miscdev = {
	.minor = MISC_DYNAMIC_MINOR,
	.name = "fes-de25-coherent",
	.fops = &dev_fops,
	.mode = 0600,
};

static int __init fes_de25_coherent_init(void)
{
	struct device_node *smmu_np;
	u32 sid = FES_DE25_COHERENT_ARENA_SMMU_STREAM_ID;
	int ret;

	mutex_init(&g_dev.lock);

	smmu_np = of_find_compatible_node(NULL, NULL, "arm,smmu-v3");
	if (!smmu_np) {
		pr_err("fes_de25_coherent: arm,smmu-v3 node not found\n");
		return -ENODEV;
	}

	g_dev.pdev = platform_device_alloc("fes-de25-coherent", PLATFORM_DEVID_NONE);
	if (!g_dev.pdev) {
		of_node_put(smmu_np);
		return -ENOMEM;
	}
	g_dev.pdev->dev.dma_coherent = true;
	g_dev.pdev->dev.coherent_dma_mask = DMA_BIT_MASK(32);
	g_dev.pdev->dev.dma_mask = &g_dev.pdev->dev.coherent_dma_mask;

	/* Populate fwspec BEFORE platform_device_add so BUS_NOTIFY_ADD_DEVICE probes SID 14. */
	ret = iommu_fwspec_init(&g_dev.pdev->dev, of_fwnode_handle(smmu_np));
	of_node_put(smmu_np);
	if (ret)
		goto err_put_pdev;

	ret = iommu_fwspec_add_ids(&g_dev.pdev->dev, &sid, 1);
	if (ret)
		goto err_put_pdev;

	ret = platform_device_add(g_dev.pdev);
	if (ret)
		goto err_put_pdev;

	if (!g_dev.pdev->dev.iommu_group) {
		pr_err("fes_de25_coherent: SMMU probe did not assign iommu_group for SID %u\n", sid);
		ret = -ENODEV;
		goto err_del_pdev;
	}

	g_dev.domain = iommu_paging_domain_alloc(&g_dev.pdev->dev);
	if (IS_ERR(g_dev.domain)) {
		ret = PTR_ERR(g_dev.domain);
		g_dev.domain = NULL;
		goto err_del_pdev;
	}

	ret = iommu_attach_device(g_dev.domain, &g_dev.pdev->dev);
	if (ret)
		goto err_free_domain;

	g_dev.regs = ioremap(LWH2F_BASE + FES_DE25_COHERENT_ARENA_PERIPHERAL_OFFSET,
			     FES_DE25_COHERENT_ARENA_CONTROL_SPAN);
	if (!g_dev.regs) {
		ret = -ENOMEM;
		goto err_detach;
	}

	ret = misc_register(&coherent_miscdev);
	if (ret)
		goto err_unmap_regs;

	pr_info("fes_de25_coherent: ready (SID=%u, version=%s)\n", sid, FES_DE25_COHERENT_VERSION);
	return 0;

err_unmap_regs:
	iounmap(g_dev.regs);
	g_dev.regs = NULL;
err_detach:
	iommu_detach_device(g_dev.domain, &g_dev.pdev->dev);
err_free_domain:
	iommu_domain_free(g_dev.domain);
	g_dev.domain = NULL;
err_del_pdev:
	platform_device_del(g_dev.pdev);
err_put_pdev:
	platform_device_put(g_dev.pdev);
	g_dev.pdev = NULL;
	return ret;
}

static void __exit fes_de25_coherent_exit(void)
{
	bool quarantined = false;

	misc_deregister(&coherent_miscdev);
	mutex_lock(&g_dev.lock);
	if (g_dev.active) {
		struct fes_coherent_grant *grant = g_dev.active;

		if (revoke_grant_locked(grant) == 0 && !grant->poisoned)
			kfree(grant);
		else
			quarantined = true;
	}
	mutex_unlock(&g_dev.lock);
	if (g_dev.regs) {
		iounmap(g_dev.regs);
		g_dev.regs = NULL;
	}
	if (!quarantined) {
		if (g_dev.domain && g_dev.pdev) {
			iommu_detach_device(g_dev.domain, &g_dev.pdev->dev);
			iommu_domain_free(g_dev.domain);
			g_dev.domain = NULL;
		}
		if (g_dev.pdev) {
			platform_device_unregister(g_dev.pdev);
			g_dev.pdev = NULL;
		}
	} else {
		pr_err("fes_de25_coherent: retaining SMMU domain and device for quarantined DMA pages\n");
	}
}

module_init(fes_de25_coherent_init);
module_exit(fes_de25_coherent_exit);

MODULE_LICENSE("GPL");
MODULE_AUTHOR("FES Project");
MODULE_DESCRIPTION("DE25-Nano Tier B bounded coherent arena driver");
MODULE_VERSION(FES_DE25_COHERENT_VERSION);
