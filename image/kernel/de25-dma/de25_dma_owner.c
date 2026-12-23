// SPDX-License-Identifier: GPL-2.0
/* Permanent platform owner and early OF-overlay exclusion. Default-off candidate. */
#include <linux/capability.h>
#include <linux/file.h>
#include <linux/fs.h>
#include <linux/io.h>
#include <linux/iommu.h>
#include <linux/miscdevice.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/notifier.h>
#include <linux/of.h>
#include <linux/of_platform.h>
#include <linux/of_reserved_mem.h>
#include <linux/platform_device.h>
#include <linux/slab.h>
#include <linux/uaccess.h>

#include "de25_dma_internal.h"
#include "de25_dma_guard.h"
#include "de25_dma_owner.h"
#include "generated/fes_de25_hps_window.h"

#define WINDOW_PROFILE "fes,de25-linux-dma-window"

#if IS_ENABLED(CONFIG_FES_DE25_DMA_PLATFORM)
/* Deliberately pinned-kernel, built-in-only API. The owner must inspect the
 * actual managed supplier graph, not guess dependencies from DT properties.
 */
#include "../../base/base.h"
#endif

struct fes_de25_owner {
	struct device *dev;
	struct iommu_domain *domain;
	struct device_node *region, *static_slot;
	void __iomem *base;
	struct mutex lock, allocation_lock;
	struct notifier_block notifier;
	struct miscdevice misc;
	struct fes_de25_dma_guard *guard;
	struct fes_de25_dma *active;
	/* The window control block, if the owner node has its second reg. It
	 * has no guard: it is in the always-running peripheral clock. Its
	 * configuration proof is the scanout guard's epoch.
	 */
	void __iomem *window_base;
	struct fes_de25_window *window_active;
	/* The window's storage: the base of the owner's reserved pool. */
	phys_addr_t window_storage;
	bool window_ready, window_leased;
	u32 next_epoch;
	bool ready, leased, static_started, static_pending, persistent_shell;
#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
	bool test_fixture, test_registered;
	struct fes_de25_dma_guard *test_borrowed_guard, *test_guard_template;
	u32 (*test_window_read)(void *context, u32 offset);
	void (*test_window_write)(void *context, u32 offset, u32 value);
	void *test_window_context;
	struct device_node test_region;
#endif
};

static int owner_acquire(void *context)
{
	struct fes_de25_owner *owner = context;
	int ret = 0;

	mutex_lock(&owner->lock);
	if (owner->leased)
		ret = -EBUSY;
	else if (!owner->ready)
		ret = -ENODEV;
	else
		owner->leased = true;
	mutex_unlock(&owner->lock);
	return ret;
}

static void owner_release(void *context)
{
	struct fes_de25_owner *owner = context;

	mutex_lock(&owner->lock);
	owner->leased = false;
	mutex_unlock(&owner->lock);
}

static u64 owner_epoch(void *context)
{
	struct fes_de25_owner *owner = context;

#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
	if (owner->test_fixture)
		return fes_de25_guard_epoch(owner->guard);
#endif
	if (iommu_get_domain_for_dev(owner->dev) != owner->domain)
		return 0;
	return fes_de25_guard_epoch(owner->guard);
}

static int owner_read(void *context, u32 offset, u32 *value)
{
	return fes_de25_guard_read(((struct fes_de25_owner *)context)->guard, offset, value);
}

static int owner_write(void *context, u32 offset, u32 value)
{
	return fes_de25_guard_write(((struct fes_de25_owner *)context)->guard, offset, value);
}

static int owner_edid(void *context, u32 *result, u8 data[FES_DE25_SCANOUT_EDID_BYTES])
{
	return fes_de25_guard_edid(((struct fes_de25_owner *)context)->guard, result, data);
}

static int owner_fence(void *context)
{
	return fes_de25_guard_fence(((struct fes_de25_owner *)context)->guard);
}

static int window_acquire(void *context)
{
	struct fes_de25_owner *owner = context;
	int ret = 0;

	mutex_lock(&owner->lock);
	if (owner->window_leased || owner->static_pending)
		ret = -EBUSY;
	else if (!owner->ready || !owner->window_ready)
		ret = -ENODEV;
	else
		owner->window_leased = true;
	mutex_unlock(&owner->lock);
	return ret;
}

static void window_release(void *context)
{
	struct fes_de25_owner *owner = context;

	mutex_lock(&owner->lock);
	owner->window_leased = false;
	mutex_unlock(&owner->lock);
}

static int window_read(void *context, u32 offset, u32 *value)
{
	struct fes_de25_owner *owner = context;

	if (!IS_ALIGNED(offset, sizeof(u32)) || offset >= FES_DE25_HPS_WINDOW_CONTROL_SPAN)
		return -EINVAL;
#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
	if (owner->test_window_read) {
		*value = owner->test_window_read(owner->test_window_context, offset);
		return 0;
	}
#endif
	*value = readl(owner->window_base + offset);
	return 0;
}

static int window_write(void *context, u32 offset, u32 value)
{
	struct fes_de25_owner *owner = context;

	if (!IS_ALIGNED(offset, sizeof(u32)) || offset >= FES_DE25_HPS_WINDOW_CONTROL_SPAN)
		return -EINVAL;
#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
	if (owner->test_window_write) {
		owner->test_window_write(owner->test_window_context, offset, value);
		return 0;
	}
#endif
	writel(value, owner->window_base + offset);
	return 0;
}

static int window_fence(void *context)
{
	struct fes_de25_owner *owner = context;
	u32 identity;
	int ret;

	/* A read back completes every earlier write on the bridge. */
	mb();
	ret = window_read(owner, FES_DE25_HPS_WINDOW_ID_OFFSET, &identity);
	if (!ret && identity != FES_DE25_HPS_WINDOW_IDENTITY)
		ret = -EIO;
	return ret;
}

/* The window block has no build register: the bitstream's identity is the
 * scanout block's, read through its guard under the same epoch.
 */
static int window_build_id(void *context, u32 build_id[4])
{
	unsigned int i;
	int ret = 0;

	for (i = 0; i < 4 && !ret; i++)
		ret = owner_read(context, FES_DE25_SCANOUT_BUILD_ID0_OFFSET + i * sizeof(u32), &build_id[i]);
	return ret;
}

static struct file *owner_window_allocate(struct fes_de25_owner *owner)
{
	struct fes_de25_window_backend backend = {
		.acquire = window_acquire, .release = window_release, .epoch = owner_epoch,
		.read32 = window_read, .write32 = window_write, .io_fence = window_fence,
		.build_id = window_build_id, .context = owner,
	};
	struct fes_de25_window *pinned;
	struct file *file;

	mutex_lock(&owner->allocation_lock);
	if (owner->window_active) {
		file = ERR_PTR(-EBUSY);
		goto out;
	}
	file = fes_de25_window_create(owner->dev, &backend, owner->window_storage, &pinned);
	if (!IS_ERR(file))
		owner->window_active = fes_de25_window_get(file);
	else if (pinned)
		owner->window_active = pinned;
out:
	mutex_unlock(&owner->allocation_lock);
	return file;
}

static struct file *owner_allocate(struct fes_de25_owner *owner)
{
	struct fes_de25_dma_backend backend = {
		.acquire = owner_acquire, .release = owner_release, .epoch = owner_epoch,
		.read32 = owner_read, .write32 = owner_write, .io_fence = owner_fence,
		.edid = owner_edid,
		.context = owner,
	};
	struct file *file;

	mutex_lock(&owner->allocation_lock);
	if (owner->active) {
		file = ERR_PTR(-EBUSY);
		goto out;
	}
	file = fes_de25_dma_create(owner->dev, &backend);
	if (!IS_ERR(file))
		owner->active = fes_de25_dma_get(file);
out:
	mutex_unlock(&owner->allocation_lock);
	return file;
}

static int owner_reap(struct fes_de25_owner *owner)
{
	int ret = 0;

	mutex_lock(&owner->allocation_lock);
	/* The window first: its machine reads the display through the scanout. */
	if (owner->window_active) {
		ret = fes_de25_window_revoke_owned(owner->window_active);
		if (!ret) {
			fes_de25_window_put(owner->window_active);
			owner->window_active = NULL;
		}
	}
	if (!ret && owner->active) {
		ret = fes_de25_dma_revoke_owned(owner->active);
		if (!ret) {
			fes_de25_dma_put(owner->active);
			owner->active = NULL;
		}
	}
	mutex_unlock(&owner->allocation_lock);
	return ret;
}

static int owner_window_reap(struct fes_de25_owner *owner)
{
	int ret = 0;

	mutex_lock(&owner->allocation_lock);
	if (owner->window_active) {
		ret = fes_de25_window_revoke_owned(owner->window_active);
		if (!ret) {
			fes_de25_window_put(owner->window_active);
			owner->window_active = NULL;
		}
	}
	mutex_unlock(&owner->allocation_lock);
	return ret;
}

static int owner_idle(struct fes_de25_owner *owner)
{
	int ret;

	/* Same order as allocation: do not race the ready/leased snapshot with
	 * allocation, owner REAP or the final client's provider release.
	 */
	mutex_lock(&owner->allocation_lock);
	mutex_lock(&owner->lock);
	ret = !owner->ready ? -ENODEV :
		(owner->active || owner->leased || owner->window_active ||
		 owner->window_leased || owner->static_pending ? -EBUSY : 0);
	mutex_unlock(&owner->lock);
	mutex_unlock(&owner->allocation_lock);
	return ret;
}

static long owner_ioctl(struct file *control, unsigned int command, unsigned long argument)
{
	struct fes_de25_owner *owner = container_of(control->private_data,
			struct fes_de25_owner, misc);
	struct file *file;
	int fd;

	if (!capable(CAP_SYS_RAWIO))
		return -EPERM;
	if (command == FES_DE25_DMA_OWNER_INFO) {
		struct fes_de25_dma_info info;

		mutex_lock(&owner->allocation_lock);
		if (!owner->active) {
			mutex_unlock(&owner->allocation_lock);
			return -ENODATA;
		}
		fes_de25_dma_info_owned(owner->active, &info);
		mutex_unlock(&owner->allocation_lock);
		return copy_to_user((void __user *)argument, &info, sizeof(info)) ? -EFAULT : 0;
	}
	if (argument)
		return -EINVAL;
	if (command == FES_DE25_DMA_OWNER_ABI)
		return FES_DE25_DMA_ABI_VERSION;
	if (command == FES_DE25_DMA_OWNER_IDLE)
		return owner_idle(owner);
	if (command == FES_DE25_DMA_OWNER_REAP)
		return owner_reap(owner);
	if (command == FES_DE25_DMA_OWNER_WINDOW_REAP)
		return owner_window_reap(owner);
	if (command == FES_DE25_DMA_OWNER_WINDOW_ABI)
		return owner->window_base ? (long)FES_DE25_DMA_WINDOW_VERSION : -ENODEV;
	if (command != FES_DE25_DMA_OWNER_ALLOC && command != FES_DE25_DMA_OWNER_WINDOW_ALLOC)
		return -ENOTTY;
	if (command == FES_DE25_DMA_OWNER_WINDOW_ALLOC && !owner->window_base)
		return -ENODEV;
	fd = get_unused_fd_flags(O_CLOEXEC);
	if (fd < 0)
		return fd;
	file = command == FES_DE25_DMA_OWNER_ALLOC ? owner_allocate(owner) : owner_window_allocate(owner);
	if (IS_ERR(file)) {
		put_unused_fd(fd);
		return PTR_ERR(file);
	}
	fd_install(fd, file);
	return fd;
}

static const struct file_operations owner_fops = {
	.owner = THIS_MODULE,
	.unlocked_ioctl = owner_ioctl,
#ifdef CONFIG_COMPAT
	.compat_ioctl = owner_ioctl,
#endif
	.llseek = noop_llseek,
};

static bool ancestor(const struct device_node *parent, const struct device_node *node)
{
	for (; node; node = node->parent)
		if (node == parent)
			return true;
	return false;
}

static void owner_retire_guard(struct fes_de25_owner *owner)
{
#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
	if (owner->test_fixture && owner->guard == owner->test_borrowed_guard) {
		owner->guard = NULL;
		return;
	}
#endif
	kfree(owner->guard);
	owner->guard = NULL;
}

static bool supplier_target(struct fes_de25_owner *owner, struct device_node *target)
{
	struct device_node *node;
	bool overlaps;
	int i;

	node = of_parse_phandle(owner->dev->of_node, "iommus", 0);
	overlaps = node && (ancestor(target, node) || ancestor(node, target));
	of_node_put(node);
	if (overlaps)
		return true;
	node = of_parse_phandle(owner->region, "fpga-mgr", 0);
	overlaps = node && (ancestor(target, node) || ancestor(node, target));
	of_node_put(node);
	if (overlaps)
		return true;
	for (i = 0; ; i++) {
		node = of_parse_phandle(owner->region, "fpga-bridges", i);
		if (!node)
			break;
		overlaps = ancestor(target, node) || ancestor(node, target);
		of_node_put(node);
		if (overlaps)
			return true;
	}
	return false;
}

static bool topology_override(struct device_node *overlay)
{
	static const char * const properties[] = {
		"fpga-bridges", "fpga-mgr", "compatible", "status", "ranges",
	};
	unsigned int i;

	for (i = 0; i < ARRAY_SIZE(properties); i++)
		if (of_find_property(overlay, properties[i], NULL))
			return true;
	return false;
}

#include "de25_dma_static.h"

static int owner_notify(struct notifier_block *nb, unsigned long action, void *data)
{
	struct fes_de25_owner *owner = container_of(nb, struct fes_de25_owner, notifier);
	struct of_overlay_notify_data *nd = data;
	struct device_node *profile;
	const char *firmware;
	int ret = 0;

	if (nd->target != owner->region) {
		if ((action == OF_OVERLAY_PRE_APPLY || action == OF_OVERLAY_PRE_REMOVE) &&
		    (ancestor(nd->target, owner->region) ||
		     ancestor(nd->target, owner->dev->of_node) ||
		     supplier_target(owner, nd->target)))
			return notifier_from_errno(-EBUSY);
		if (!ancestor(owner->region, nd->target))
			return NOTIFY_OK;
	}
	mutex_lock(&owner->lock);
	if (action == OF_OVERLAY_PRE_APPLY && nd->overlay &&
	    topology_override(nd->overlay)) {
		ret = -EINVAL;
		goto done;
	}
	if (IS_ENABLED(CONFIG_FES_DE25_STATIC_EXPANSION) &&
	    owner->persistent_shell && nd->target == owner->static_slot) {
		ret = owner_persistent_shell_notify(owner, action, nd);
		goto done;
	}
	if ((action == OF_OVERLAY_PRE_APPLY || action == OF_OVERLAY_PRE_REMOVE) &&
	    (owner->leased || owner->window_leased)) {
		ret = -EBUSY;
		goto done;
	}
	if (IS_ENABLED(CONFIG_FES_DE25_STATIC_EXPANSION) &&
	    nd->target == owner->static_slot) {
		ret = owner_static_notify(owner, action, nd);
		goto done;
	}

	switch (action) {
	case OF_OVERLAY_PRE_APPLY:
	case OF_OVERLAY_PRE_REMOVE:
		if (action == OF_OVERLAY_PRE_APPLY && nd->target == owner->region &&
		    (static_profile(nd->overlay) || persistent_shell_profile(nd->overlay))) {
			if (!IS_ENABLED(CONFIG_FES_DE25_STATIC_EXPANSION)) {
				ret = -EOPNOTSUPP;
				break;
			}
			if (!(static_profile(nd->overlay) ? static_base_valid(nd->overlay) :
			      persistent_base_valid(nd->overlay))) {
				ret = -EINVAL;
				break;
			}
		}
		/* Exclude allocation before the stock notifier can program or detach.
		 * Only a full root load clears a previous static-persona attempt.
		 */
		owner->ready = false;
		owner->window_ready = false;
		owner_retire_guard(owner);
		if (nd->target == owner->region)
			owner_clear_static(owner);
		else if (owner->static_slot)
			owner->static_started = true;
		break;
	case OF_OVERLAY_POST_APPLY:
		if (nd->target != owner->region || owner->leased || owner->ready ||
		    !nd->overlay || of_property_read_string(nd->overlay, "firmware-name", &firmware) ||
		    !*firmware)
			break;
		if (IS_ENABLED(CONFIG_FES_DE25_STATIC_EXPANSION) &&
		    static_profile(nd->overlay)) {
			if (owner->static_slot || !static_base_valid(nd->overlay)) {
				ret = -EINVAL;
				break;
			}
			owner->static_slot = of_get_child_by_name(owner->region, STATIC_SLOT);
			if (!owner->static_slot)
				ret = -EINVAL;
			break;
		}
		if (IS_ENABLED(CONFIG_FES_DE25_STATIC_EXPANSION) &&
		    persistent_shell_profile(nd->overlay)) {
			if (owner->static_slot || !persistent_base_valid(nd->overlay)) {
				ret = -EINVAL;
				break;
			}
			owner->static_slot = of_get_child_by_name(owner->region, STATIC_SLOT);
			if (!owner->static_slot) {
				ret = -EINVAL;
				break;
			}
			owner->persistent_shell = true;
			ret = owner_arm_guard(owner);
			if (ret) {
				owner_clear_static(owner);
				break;
			}
			if (owner->window_base)
				owner->window_ready = true;
			break;
		}
		profile = of_get_compatible_child(nd->overlay, "fes,de25-linux-dma-scanout");
		if (!profile)
			break;
		of_node_put(profile);
		ret = owner_arm_guard(owner);
		/* A window profile without the owner's window block arms nothing. */
		profile = ret || !owner->window_base ? NULL :
			of_get_compatible_child(nd->overlay, WINDOW_PROFILE);
		if (profile) {
			of_node_put(profile);
			owner->window_ready = true;
		}
		break;
	}
done:
	mutex_unlock(&owner->lock);
	return notifier_from_errno(ret);
}

/* Only a permanent base-tree device and protected built-in suppliers can own
 * the translation lifetime. get_device/devm references cannot replace binding.
 * Candidate kernels must disable sysfs unbind on these supplier drivers; no DT
 * property or module parameter can waive these checks.
 */
static bool permanent_node(struct device_node *node)
{
	if (!node)
		return false;
	for (; node; node = node->parent)
		if (of_node_check_flag(node, OF_DYNAMIC) || of_node_check_flag(node, OF_OVERLAY))
			return false;
	return true;
}

#if IS_ENABLED(CONFIG_FES_DE25_DMA_PLATFORM)
static int protected_dependencies(struct device *dev, struct device *probe,
		unsigned int depth, unsigned int *remaining, bool supplier)
{
	struct device_driver *driver;
	struct device_link *link;
	int ret = 0;

	if (!dev)
		return 0;
	if (depth == 32 || !*remaining)
		return -ELOOP;
	--*remaining;
	if (dev->of_node && !permanent_node(dev->of_node))
		return -EOPNOTSUPP;
	if (dev != probe && !device_trylock(dev))
		return -EPROBE_DEFER;
	driver = dev->driver;
	if (supplier && !driver)
		ret = -EPROBE_DEFER;
	else if (driver && (driver->owner || !driver->suppress_bind_attrs))
		ret = -EOPNOTSUPP;
	if (dev != probe)
		device_unlock(dev);
	if (ret)
		return ret;
	list_for_each_entry_rcu(link, &dev->links.suppliers, c_node, device_links_read_lock_held()) {
		ret = protected_dependencies(link->supplier, probe, depth + 1, remaining, true);
		if (ret)
			return ret;
	}
	ret = protected_dependencies(dev->parent, probe, depth + 1, remaining, false);
	if (ret)
		return ret;
	/* Reject a binding changed while its own dependencies were checked. */
	if (dev != probe && !device_trylock(dev))
		return -EPROBE_DEFER;
	ret = dev->driver == driver ? 0 : -EPROBE_DEFER;
	if (dev != probe)
		device_unlock(dev);
	return ret;
}
#endif

static int protected_driver_chain(struct device *dev, struct device *probe)
{
#if IS_ENABLED(CONFIG_FES_DE25_DMA_PLATFORM)
	unsigned int remaining = 256;
	int index, ret;

	/* Probe already holds its own device lock. Never wait on another device
	 * under it: teardown can take the reverse order. SRCU retains link nodes
	 * while walking parents and transitive suppliers; busy bindings defer.
	 */
	index = device_links_read_lock();
	ret = protected_dependencies(dev, probe, 0, &remaining, false);
	device_links_read_unlock(index);
	return ret;
#else
	return -EOPNOTSUPP;
#endif
}

static int protected_supplier(struct device_node *node)
{
	struct platform_device *pdev;
	int ret;

	if (!permanent_node(node))
		return -EOPNOTSUPP;
	pdev = of_find_device_by_node(node);
	if (!pdev)
		return -EPROBE_DEFER;
	ret = protected_driver_chain(&pdev->dev, NULL);
	/* Recheck the supplier after its ancestor bindings have been checked. */
	if (!ret) {
		if (!device_trylock(&pdev->dev))
			ret = -EPROBE_DEFER;
		else {
			ret = pdev->dev.driver ? 0 : -EPROBE_DEFER;
			device_unlock(&pdev->dev);
		}
	}
	put_device(&pdev->dev);
	return ret;
}

static int owner_group_member(struct device *dev, void *expected)
{
	return dev == expected ? 0 : -EOPNOTSUPP;
}

static int owner_validate(struct platform_device *pdev, struct fes_de25_owner *owner)
{
	struct device *dev = &pdev->dev;
	struct of_phandle_args spec;
	struct iommu_group *group;
	struct device_node *node;
	int count, i, ret;

	if (!permanent_node(dev->of_node) || !dev->driver || !dev->driver->suppress_bind_attrs)
		return -EOPNOTSUPP;
	ret = protected_driver_chain(dev, dev);
	if (ret)
		return ret;
	owner->domain = iommu_get_domain_for_dev(dev);
	if (!owner->domain || (owner->domain->type != IOMMU_DOMAIN_DMA &&
	    owner->domain->type != IOMMU_DOMAIN_DMA_FQ))
		return -EOPNOTSUPP;
	group = iommu_group_get(dev);
	if (!group)
		return -EOPNOTSUPP;
	ret = iommu_group_for_each_dev(group, dev, owner_group_member);
	iommu_group_put(group);
	if (ret)
		return ret;
	if (of_count_phandle_with_args(dev->of_node, "iommus", "#iommu-cells") != 1)
		return -EINVAL;
	ret = of_parse_phandle_with_args(dev->of_node, "iommus", "#iommu-cells", 0, &spec);
	if (ret)
		return ret;
	ret = spec.args_count != 1 || spec.args[0] != FES_DE25_SCANOUT_SMMU_STREAM_ID ||
		!of_device_is_compatible(spec.np, "arm,smmu-v3") ? -EINVAL : protected_supplier(spec.np);
	of_node_put(spec.np);
	if (ret)
		return ret;
	owner->region = of_parse_phandle(dev->of_node, "fes,fpga-region", 0);
	if (!owner->region)
		return -EINVAL;
	if (!of_device_is_compatible(owner->region, "fpga-region") ||
	    !owner->region->parent || owner->region->parent->parent)
		return -EOPNOTSUPP;
	ret = protected_supplier(owner->region);
	if (ret)
		return ret;
	/* This first owner supports a direct, permanent region/manager topology. */
	node = of_parse_phandle(owner->region, "fpga-mgr", 0);
	if (!node)
		return -EINVAL;
	ret = protected_supplier(node);
	of_node_put(node);
	if (ret)
		return ret;
	count = of_count_phandle_with_args(owner->region, "fpga-bridges", NULL);
	/* The Terasic Agilex5 base region has no Linux bridge list; its manager
	 * delegates configuration sequencing to SDM. Preserve that topology.
	 */
	if (count == -ENOENT)
		count = 0;
	if (count < 0)
		return count;
	for (i = 0; i < count; i++) {
		node = of_parse_phandle(owner->region, "fpga-bridges", i);
		ret = protected_supplier(node);
		of_node_put(node);
		if (ret)
			return ret;
	}
	return 0;
}

int fes_de25_owner_probe(struct platform_device *pdev)
{
	struct fes_de25_owner *owner;
	struct resource *resource;
	struct reserved_mem *rmem;
	struct device_node *pool;
	int ret;

	if (!IS_ENABLED(CONFIG_FES_DE25_DMA_PLATFORM))
		return -EOPNOTSUPP;
	owner = devm_kzalloc(&pdev->dev, sizeof(*owner), GFP_KERNEL);
	if (!owner)
		return -ENOMEM;
	owner->dev = &pdev->dev;
	mutex_init(&owner->lock);
	mutex_init(&owner->allocation_lock);
	ret = owner_validate(pdev, owner);
	if (ret)
		goto put_region;
	resource = platform_get_resource(pdev, IORESOURCE_MEM, 0);
	if (!resource || resource->start != FES_DE25_SCANOUT_ARCHITECTURAL_LW_BASE +
	    FES_DE25_SCANOUT_PERIPHERAL_OFFSET || resource_size(resource) != FES_DE25_SCANOUT_CONTROL_SPAN) {
		ret = -EINVAL;
		goto put_region;
	}
	/* Mapping reserves the resource but performs no fabric access at probe. */
	owner->base = devm_ioremap_resource(&pdev->dev, resource);
	if (IS_ERR(owner->base)) {
		ret = PTR_ERR(owner->base);
		goto put_region;
	}
	/* An optional second reg is exactly the window control block. */
	resource = platform_get_resource(pdev, IORESOURCE_MEM, 1);
	if (resource) {
		if (resource->start != FES_DE25_SCANOUT_ARCHITECTURAL_LW_BASE +
		    FES_DE25_HPS_WINDOW_PERIPHERAL_OFFSET ||
		    resource_size(resource) != FES_DE25_HPS_WINDOW_CONTROL_SPAN ||
		    platform_get_resource(pdev, IORESOURCE_MEM, 2)) {
			ret = -EINVAL;
			goto put_region;
		}
		owner->window_base = devm_ioremap_resource(&pdev->dev, resource);
		if (IS_ERR(owner->window_base)) {
			ret = PTR_ERR(owner->window_base);
			owner->window_base = NULL;
			goto put_region;
		}
		/* The window's storage is the owner's own reserved pool, which
		 * the tree pins where the F2SDRAM firewall admits the fabric. It
		 * is not bound as the device's DMA memory: a per-device coherent
		 * pool is handed out before the IOMMU path, by physical address.
		 * The scanout allocates from the global CMA. Without the pool no
		 * window may be offered.
		 */
		pool = of_parse_phandle(pdev->dev.of_node, "memory-region", 0);
		rmem = pool ? of_reserved_mem_lookup(pool) : NULL;
		ret = rmem ? fes_de25_window_pool_check(of_device_is_compatible(pool, "fes,de25-window-pool"),
				of_property_read_bool(pool, "reusable"), of_property_read_bool(pool, "no-map"),
				rmem->base, rmem->size) : -ENODEV;
		of_node_put(pool);
		if (ret) {
			owner->window_base = NULL;
			goto put_region;
		}
		owner->window_storage = rmem->base;
	}
	owner->notifier.notifier_call = owner_notify;
	owner->notifier.priority = 100; /* before stock of-fpga-region (priority 0) */
	ret = of_overlay_notifier_register(&owner->notifier);
	if (ret)
		goto put_region;
	owner->misc = (struct miscdevice) {
		.minor = MISC_DYNAMIC_MINOR, .name = "fes-de25-scanout", .fops = &owner_fops,
		.parent = &pdev->dev, .mode = 0600,
	};
	ret = misc_register(&owner->misc);
	if (ret) {
		of_overlay_notifier_unregister(&owner->notifier);
		owner_clear_static(owner);
		goto put_region;
	}
	platform_set_drvdata(pdev, owner);
	return 0;
put_region:
	of_node_put(owner->region);
	return ret;
}

void fes_de25_owner_remove(struct platform_device *pdev)
{
	struct fes_de25_owner *owner = platform_get_drvdata(pdev);

	/* Permanent base nodes, no unbind attributes, built-in protected suppliers,
	 * and module pins on files/owner/exposure prevent supported active removal.
	 */
	WARN_ON(owner->leased || owner->active || owner->window_leased || owner->window_active);
	misc_deregister(&owner->misc);
	of_overlay_notifier_unregister(&owner->notifier);
	owner_clear_static(owner);
	owner_retire_guard(owner);
	of_node_put(owner->region);
}

#if IS_ENABLED(CONFIG_FES_DE25_DMA_KUNIT_TEST)
struct fes_de25_owner *fes_de25_owner_test_create(struct device *dev,
		struct fes_de25_dma_guard *guard)
{
	struct fes_de25_owner *owner = kzalloc(sizeof(*owner), GFP_KERNEL);

	if (!owner)
		return NULL;
	owner->dev = dev;
	owner->test_fixture = true;
	owner->region = &owner->test_region;
	owner->guard = guard;
	owner->test_borrowed_guard = guard;
	owner->ready = !!guard;
	mutex_init(&owner->lock);
	mutex_init(&owner->allocation_lock);
	return owner;
}

int fes_de25_owner_test_attach(struct fes_de25_owner *owner, struct device_node *region,
		struct fes_de25_dma_guard *transport)
{
	int ret;

	if (owner->test_registered || owner->leased || owner->ready || !region || !transport)
		return -EINVAL;
	owner->region = of_node_get(region);
	owner->base = transport->base;
	owner->test_guard_template = transport;
	owner->notifier.notifier_call = owner_notify;
	owner->notifier.priority = 100;
	ret = of_overlay_notifier_register(&owner->notifier);
	if (ret) {
		of_node_put(owner->region);
		owner->region = &owner->test_region;
		return ret;
	}
	owner->test_registered = true;
	return 0;
}

void fes_de25_owner_test_detach(struct fes_de25_owner *owner)
{
	if (!owner->test_registered)
		return;
	of_overlay_notifier_unregister(&owner->notifier);
	owner_clear_static(owner);
	of_node_put(owner->region);
	owner->region = &owner->test_region;
	owner->test_registered = false;
}

long fes_de25_owner_test_ioctl(struct fes_de25_owner *owner, unsigned int command,
		unsigned long argument)
{
	struct file control = { .private_data = &owner->misc };

	return owner_fops.unlocked_ioctl(&control, command, argument);
}

struct file *fes_de25_owner_test_allocate(struct fes_de25_owner *owner)
{
	return owner_allocate(owner);
}

int fes_de25_owner_test_reap(struct fes_de25_owner *owner)
{
	return owner_reap(owner);
}

int fes_de25_owner_test_notify(struct fes_de25_owner *owner, unsigned long action)
{
	struct of_overlay_notify_data data = { .target = owner->region };

	return notifier_to_errno(owner_notify(&owner->notifier, action, &data));
}

int fes_de25_owner_test_override(struct fes_de25_owner *owner, const char *name)
{
	struct property property = { .name = (char *)name };
	struct device_node overlay = { .properties = &property };
	struct of_overlay_notify_data data = { .target = owner->region, .overlay = &overlay };

	return notifier_to_errno(owner_notify(&owner->notifier, OF_OVERLAY_PRE_APPLY, &data));
}

int fes_de25_owner_test_ancestor(struct fes_de25_owner *owner, unsigned long action)
{
	struct device_node parent = { };
	struct of_overlay_notify_data data = { .target = &parent };
	int ret;

	owner->test_region.parent = &parent;
	ret = notifier_to_errno(owner_notify(&owner->notifier, action, &data));
	owner->test_region.parent = NULL;
	return ret;
}

int fes_de25_owner_test_dependencies(struct device *dev)
{
	return protected_driver_chain(dev, NULL);
}

int fes_de25_owner_test_window(struct fes_de25_owner *owner,
		u32 (*read)(void *context, u32 offset),
		void (*write)(void *context, u32 offset, u32 value), void *context,
		phys_addr_t storage)
{
	if (!read || !write || owner->window_base)
		return -EINVAL;
	/* The test supplies the physical range the tree would reserve. */
	owner->window_storage = storage;
	/* A fixture block: only the test accessors ever reach it. */
	owner->window_base = (void __iomem *)owner;
	owner->test_window_read = read;
	owner->test_window_write = write;
	owner->test_window_context = context;
	mutex_lock(&owner->lock);
	owner->window_ready = owner->ready;
	mutex_unlock(&owner->lock);
	return 0;
}

struct file *fes_de25_owner_test_window_allocate(struct fes_de25_owner *owner)
{
	return owner_window_allocate(owner);
}

void fes_de25_owner_test_destroy(struct fes_de25_owner *owner)
{
	WARN_ON(owner->leased || owner->active || owner->window_leased || owner->window_active);
	fes_de25_owner_test_detach(owner);
	owner_retire_guard(owner);
	kfree(owner);
}
#endif
