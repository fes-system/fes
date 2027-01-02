# DE25 permanent-owner kernel candidate

The development kernel includes `CONFIG_DYNAMIC_DEBUG=y`. Debug messages remain
disabled until explicitly selected through debugfs or a boot-time query. This
keeps the vendor manager/service's existing before/after secure-call messages
available without changing their commands, timeouts or failure retention. The
owner also logs entry and return around its first guarded register claim.

On a claimed diagnostic kit running this kernel, the following query enables
those existing sites after mounting debugfs if necessary:

```sh
printf '%s\n' 'file stratix10-soc.c +p' 'file stratix10-svc.c +p' \
  'file de25_dma_static.h +p' > /sys/kernel/debug/dynamic_debug/control
```

UART also needs a console threshold that includes DEBUG messages. In the same
diagnostic shell, save all four current printk settings before raising it:

```sh
printk_before=$(cat /proc/sys/kernel/printk)
printf '8\n' > /proc/sys/kernel/printk
printf '<7>FES_SDM_TRACE_READY\n' > /dev/kmsg
```

Verify that marker on the owned UART before the single approved load. After a
healthy diagnostic run, restore all four settings with
`printf '%s\n' "$printk_before" > /proc/sys/kernel/printk` and disable the sites
enabled for the trial. If the transfer becomes uncertain, retain its trace and
follow the recorded recovery procedure; these debug settings do not clear it.

Use `-p` with the same queries to disable them. Retain UART from before the
load. A secure-call entry without its return narrows the failure to that call;
an owner guard entry without its return instead identifies the later register
probe. Missing messages alone prove neither phase: check that the exact kernel
contains and enables each selected site. These logs do not interrupt a stuck
secure call, fence DMA or authorize another load after uncertainty. Verbose
diagnostic timing is separate from ordinary hardware acceptance.

This opt-in preparation recipe builds a separate AArch64 kernel and base DTB
from the exact Terasic source, configuration, SDK and builder locked by
[the DMA kernel tests](../de25-dma/linux.lock.toml). It does not assemble an SD
image, replace the normal vendor kernel, deploy anything or enable normal FES
runtime admission.

`--static-expansion` explicitly prepares the default-off cold base/persona
option. Ordinary builds keep it disabled. The producer verifies the final
configuration against the actual embedded Image configuration and records the
selected mode. Only an enabled, matching candidate carries
`de25-cold-persona-retained-v1`; the image constructor independently checks that
configuration and propagates the contract into the kernel receipt. The runtime
requires that contract after matching the running kernel notes before any
static startup programming. This option does not assemble, install or boot an
image, select a runtime package or qualify physical partial reconfiguration.
The managed-base recipe consumes that same locked compiler/builder pair and
initializes its private build volume with the pinned image's existing ownership.
It does not substitute a newer userspace container for the kernel SDK lock.

The profile makes the DMA owner, FPGA manager, FPGA region and bridge framework
built-in. Its source-bound patch disables sysfs bind/unbind on the region,
manager, Stratix10 service and simple-pm-bus ancestor drivers only when
FES_DE25_DMA_PLATFORM is enabled. In the locked source, simple-pm-bus is built
with CONFIG_OF; there is no independent SIMPLE_PM_BUS option. The recipe
requires built-in OF and verifies the linked bus probe symbol. The real board's
SMMU is a child of that bound bus. Leaving the bus unbindable
would allow removal of a protected supplier through its parent.
The same default-off profile repairs the manager's data-write loop: permanent
submission errors return their original errno, buffer/queue backpressure waits
for a callback, and the complete write phase has a 30-second jiffies deadline.
Every callback wait is capped by both the existing five-second buffer timeout
and that remaining phase budget. An error wins over simultaneous progress bits.
The deadline is manager-owned and persists across Linux scatter/gather fragment
callbacks. Completion polling also counts command and spurious-callback time
against its existing five-second phase budget.

The same flag bounds service buffer-claim inactivity and honors thread stop.
Busy polling yields; failure reports no buffers as returned. The manager marks
uncertainty before sending a request and retains it after any programming-phase
failure. A new caller is refused before commands or buffer-lock reset; failed
calls cannot resume write/complete. Only confirmed completion, all returned
buffers and a joined worker with no final error clear that state. There is no
userspace clear operation. Built-in protected suppliers keep the failed
manager and its buffers alive for that kernel epoch. This is not an SDM abort,
DMA drain or proof that reboot fences a failed transfer. Synchronous secure
calls and shared-service mutex waits still need qualification.

The same DE25 profile now allocates service buffers through
`dma_alloc_coherent` on the service device with a 29-bit mask. It shares the
DMA API's IOVA allocator instead of attaching a second allocator to the DMA
domain. The entire returned range must fit the SDM's 512 MiB address window;
allocation or range failure returns an error without publishing a buffer.
The manager orders coherent writes before submission and does not apply a
second streaming mapping. While `use_dma_mem` is enabled,
`stratix10_svc_async_send` refuses commands carrying `payload` or
`payload_output` buffers with `-EOPNOTSUPP`, `stratix10_svc_send` refuses
`COMMAND_MBOX_SEND_CMD` output buffers with `-EOPNOTSUPP`, and
`stratix10_get_physical_address` warns and refuses to call `virt_to_phys()` on
coherent allocations. Buffer-free async commands (such as hwmon reads) and
synchronous FPGA configuration continue normally. Buffer return still requires the existing firmware
completion path; uncertain transfers retain their storage. Unknown frees warn
without corrupting the global buffer list, and teardown leaves the DMA API's
domain under framework ownership.

The manager has two service buffers of 8 MiB in this profile, not the vendor's
four of 512 KiB, so the boot firmware takes a core of up to 8 MiB in one secure
call. In 512 KiB buffers a 2 MB core took four calls. Each came only after a
copy and a thread switch to CPU 0, while the SDM can use up such a piece within
a few milliseconds, so a busy CPU could leave it without data in the middle of a
core. That can hang the SDM until the power is switched off (issue 96):
[on J8G](../../../docs/validation/2026-12-24-de25-late-core-piece/summary.md)
one piece that came 20 ms late did it, and 200 whole cores went through with a
busy CPU.

The SDM takes four blocks of 1,048,560 bytes at once. The firmware sends the
next one when the service asks which are finished, so a core above 4,194,240
bytes depends on that loop too. The loop therefore runs at the lowest real-time
priority, ahead of ordinary threads, and sleeps between two questions. How fast
the SDM uses up a block has not been measured. The buffers take 16 MiB at boot
instead of 2 MiB. They are mapped through the SMMU, so they need no contiguous
memory.

This adapts [Altera's upstream coherent-buffer support](https://github.com/torvalds/linux/commit/e71c3dea1f60fc9039120f62965bfa6b0bb5a2d1)
to the locked Terasic driver's existing raw-IOVA completion lookup and SMC
offset convention. The source hashes bind both suppliers together. The
allocation fault/boundary test and AArch64 compilation are off-board checks;
they do not establish native partial programming or identify the retained
board stall's cause. A new kernel changes its notes and requires matching
image metadata and fresh physical acceptance.

The [actual-function proofs](../de25-fpga/README.md) exercise the selected source
and retain hanging original controls and a retry regression. Normal runtime
admission remains closed.

The pinned SMMUv3 and Agilex5 clock drivers already disable bind attributes.
The clock source remains unchanged. The SMMUv3 changes described below are
source-bound and default off. No timing, DMA translation or hardware qualification
check is waived.

## Bluetooth events through a USB hub

The profile also patches the `dwc2` USB host driver. A Bluetooth adapter is a
full speed device behind the board's high speed hub, so each packet needs a
start split and then a complete split that fetches it. For interrupt endpoints
the hub keeps the packet for a few microframes only. `dwc2` needs an interrupt
handled within 125 us for each step, and when it is late the packet is gone.
`btusb` then reads the following HCI events from the wrong place, and command
replies or flow control credits go missing.

The patched driver runs the adapter's HCI event endpoint with bulk splits,
whose result the hub holds until it is fetched. A timer keeps the endpoint to
its polling interval. Other interrupt endpoints are unchanged.

## Checked SDM containment candidate

`--sdm-containment` explicitly enables `CONFIG_FES_DE25_SDM_CONTAINMENT`;
ordinary preparation leaves it disabled, independently of static expansions.
This candidate requires sole FPGA service ownership. Enabling the option
excludes the stock temperature/voltage monitor, remote-system-update and FCS
client drivers, including modular forms; these services are unavailable in
this opt-in configuration. Ordinary preparation preserves the vendor choices.
The controller's live sole-owner check still refuses an unexpected client.
The producer records this choice and checks the final and embedded Image
configuration. The image assembler verifies the same choice and full supplier
profile before deriving the kernel-note identity. New headers must be absent
before patching; complete input/result and patch hashes bind all eight files.

On a programming error, the candidate serializes controller admission, retains
the permanent service owner, and requests a checked abort entry for SDM SID10.
The first result is cached, including failure; no later request retries the
hardware operation or reopens the stream in that kernel epoch. Another already
admitted service client causes refusal before a hardware operation. Known
manager errors invoke containment before worker join; errors discovered only
at join invoke it afterward. Original programming errors and buffers remain
retained. The implementation does not take the SDM mailbox mutex.

This is an unqualified containment candidate. It cannot interrupt a stalled
secure call, prove retirement of upstream/queued transactions, preserve a
fence across reset, or authorize freeing buffers, retry or reboot. The existing
built-in owner and unbind protections remain prerequisites. Source-function
models substitute kernel locks, IOMMU iteration, entry-update and command
completion helpers; whole-kernel compilation and physical qualification are
separate. See [the source proofs](../de25-fpga/README.md). A build does not
authorize a kit change or intentional failed-transfer injection.

The base-tree owner sits at /dma-owner@20010200, outside any overlay. Its
control resource and SID come from the generated scanout constants; its IOMMU
and FPGA-region phandles refer to the actual pinned board tree. The existing
SDM-managed region has no Linux bridge list and retains that topology. The owner
has no dma-coherent declaration: physical fabric coherence is not established.
The IOMMU remains in strict translated-DMA mode.

Run from committed source with the authenticated C++ SDK/image output:

```sh
python3 scripts/de25_kernel_platform.py \
  --cache /absolute/private/kernel-cache.git \
  --image-output /absolute/retained/linux-image-output \
  --output /absolute/new/kernel-owner-output --jobs 8
```

The output must be new and separate from image inputs. At least 30 GiB must be
free. The named private container reports a heartbeat every 30 seconds and has
a two-hour maximum; only that container is stopped on timeout. The source cache
and committed snapshot are read-only during the build; patches apply only to its
private source copy. Whole-file input/result hashes and the patch hash must
match. The recipe reuses the existing locked image builder and kernel extraction
helpers.

The build enables `CONFIG_FES_DE25_STATIC_EXPANSION=y` and records
`"hdmi_pr_shell_contract": "de25-hdmi-pr-shell-v1"` by default (pass
`--no-static-expansion` only for negative testing). Managed DE25 Linux images
(`managed_base`, `managed_factory`, `make build BOARD=de25-nano`) require this
capability and verify `/usr/share/fes/kernel-modules.json` against the built
kernel's `kernel_notes_sha256`. Live partial reconfiguration inside the
persistent shell also requires the locked PR BL31 FIT (`14e909c7...`, installed
as `/u-boot.itb` on Linux-only cards or `/FES/LINUX.ITB` on dual-boot cards; see
[image/de25-nano/pr-isolation-fix/README.md](../../de25-nano/pr-isolation-fix/README.md)).

The build verifies required built-ins, release 6.12.11-fes-de25-owner, absence of
KUnit hooks, required linked symbols, and the compiled DTB using the exact pinned
libfdt implementation. Outputs include Image, de25-owner.dtb, kernel.config,
System.map, vmlinux.symvers, config.diff and source/hash/job receipts. FPGA drivers
are built-in; the vendor's old modules must not be reused with this kernel.

This is build preparation. It does not establish that the physical supplier
graph passes admission or that this kernel boots the board. Still required:
actual SDM firmware loading and userspace control-syscall tests, matching
candidate rootfs and boot integration, physical SID/domain/firewall/DDR acceptance, managed MENU and
normal core lifecycle/recovery. The owner and device-tree description must not
be mistaken for package authentication or a safe probe of unknown fabric.

The separate offline assembler prepares that matching rootfs and boot image:

```sh
python3 scripts/de25_owner_image.py \
  --base /absolute/verified/headless-linux-output \
  --kernel /absolute/verified/kernel-owner-output \
  --output /absolute/new/owner-image-output
```

It authenticates the existing headless image receipt and candidate kernel,
preserves the userspace libraries and tools, removes the old vendor module
tree, and replaces the release marker, FPGA startup check and module manifest.
It prefixes the preserved device-manager rules with an explicit owner-only
mode-600 rule, including chmod for an existing devtmpfs node. The standalone
userspace check verifies that mode and root ownership after mdev has run; it
uses fstat directly and does not require a stat utility in the headless rootfs.
The startup check requires the built-in drivers and owner device. The assembler
replaces only the kernel and DTB in a private copy of the vendor FAT partition;
U-Boot, its boot script, the partition geometry and unrelated boot dependencies
retain their locked bytes. It uses the existing boot parser and image verifier.
No filesystem is mounted and no block device is opened.

Two independent assemblies must have identical image, rootfs, archive and boot
prefix hashes. The pinned unprivileged media-tool container has a 30-minute
limit and a 30-second heartbeat. Outputs include owner-image.json,
boot-contract.json and first-boot-expectation.json for the existing read-only
first-boot collector. Recheck with `python3 scripts/de25_owner_image.py --verify
/absolute/owner-image-output` using the same committed source and e2fsprogs on
PATH. Each new output is an opt-in candidate with no inherited hardware
acceptance; normal runtime admission stays closed. The SDK and standard
headless image selection are unchanged. The
[dated physical record](../../../docs/validation/2026-10-31-de25-owner-binding/README.md)
identifies the kernel/image producers exercised on the board, including the
protected parent bus, persistent permissions and real userspace refusal tests.

The copied factory-boot artifacts are reference inputs for the shared boot
verifier, not instructions to replace the kit's approved HPS-first QSPI baseline.
Assembling an image does not install it or authorize a new flash operation.

After a separately delivered candidate boots, and before applying any FPGA
overlay, the claimed idle board can run the
[userspace refusal check](owner_unconfigured.c):

```sh
aarch64-buildroot-linux-gnu-gcc -std=c11 -O2 -Wall -Wextra -Werror -static \
  -o owner_unconfigured image/kernel/de25-platform/owner_unconfigured.c
./owner_unconfigured --boot-id <observed-candidate-boot-UUID>
```

Compile with the locked image SDK. The check requires the exact candidate
kernel, board/rootfs and observed boot identity, then holds the existing DE25
computer maintenance lock. It opens the root-only owner character device and
checks its sysfs device number and CLOEXEC flag. It queries owner ABI3 before
issuing any control request, refusing older or unreadable protocols. Actual
ioctl calls must refuse
unknown commands, nonzero arguments and allocation before a known configuration;
a forked child drops all capabilities and must receive EPERM. The parent checks
that allocation is still refused afterward. It never publishes a frame or maps
MMIO. Unexpected allocation is a failure: it reaps only the new grant it just
received and closes that descriptor; EBUSY never triggers a reap. Use only
before configuration and while the whole board is exclusively claimed. The
maintenance lock alone does not serialize arbitrary root FPGA loaders.

Compiling this check, running its host-refusal path or passing KUnit does not
establish a userspace syscall pass. Its pass marker is evidence only when
observed on the identified candidate board boot.

The matched root manifest now identifies `de25-hps-first-retained-v1` and the
SHA256 of the Image's linked note range. The assembler requires the kernel
receipt's complete supplier-source profile to match this source, then derives
the notes from its checked Image/System.map. The runtime compares them with
`/sys/kernel/notes` before configfs access, so a stale kernel sharing the same
release string cannot inherit this programming contract. This does not enable
normal runtime admission or establish hardware fencing after a failed load.

## Explicit allocated-buffer diagnostic

`owner_scanout.c` is an uninstalled maintenance test for this kernel's owner
ABI 3, including a pre-allocation owner-version query and observed build identity. It requires root, the exact AArch64 kernel/model/rootfs identity, an
observed boot UUID, the exclusive maintenance lease and a root-owned mode-0600
owner control device whose device number matches sysfs. Compile with the
selected AArch64 C SDK, with `-std=c11 -Wall -Wextra -Werror -O2`.

Before running `owner_scanout --boot-id UUID`, the caller must claim the board
and verify its SD CID, running kernel notes and matching image receipt, then
load and verify the selected HPS-first `--linux-dma` scanout artifact. Its
source-bound timing and generated-interconnect checks must pass first. The
program does not program an FPGA, accept CPU physical/DMA addresses or admit a
production profile. Do not run it against a foreign or uncertain configuration.

It obtains a CLOEXEC grant from the permanent owner and validates every geometry
field. It maps only the current back slot, writes three distinct colored frames
with a white corner marker and contrasting lower-right quadrant, unmaps before
publication, and requires each exact complete-frame acknowledgement before
reusing the previous front slot. Every completion wait has a five-second
monotonic deadline, and the process has a 30-second alarm. The image is held for
two seconds after each acknowledgement for external capture. A final healthy
observation precedes the single owner REAP request that must prove STOP/drain.
A syscall stall still requires kernel/secure-call qualification; the alarm does
not prove physical fencing.

On uncertainty it neither retries a publication nor requests owner REAP, and
never removes an overlay or firmware. Closing its grant is not a drain proof;
the permanent owner retains uncertain backing. A failed REAP is not retried.
The caller must preserve the configuration on failure rather than unload it.

The native syscall model in `tests/fixtures/de25_owner_scanout_model.c` runs
the actual test control flow and checks both-slot reuse, frame byte layout,
metadata/refusal, missing/wrong completion, hardware faults and single-REAP
behavior. It models the kernel ABI, not kernel code, SMMU translation, memory
traffic or physical drain. Run `python3 -m unittest discover -s tests -p
 test_de25_owner_scanout.py -v` from the FES root (without the displayed line
break). Physical allocated-buffer/HDMI acceptance remains pending.

Before closing a failed grant, the diagnostic prints `CACHED_FAILURE_INFO`
from the kernel's INFO operation. This reads cached metadata without issuing
another hardware snapshot, publication or reap. Last-close revocation can
prove STOP/drain and CLEAR, which otherwise destroys the original fault record.
The cached record is evidence about the failed attempt, not a drain proof.

For mapping observation, `owner_scanout --boot-id UUID --allocation-only`
validates the same initial grant and reaps it while still unexposed. It never
maps pixels, issues PUBLISH/POLL, or starts frame reads. Kernel `iommu:map`
and `iommu:unmap` tracing can observe that allocation; the tool still accepts
and exposes no CPU physical or DMA address. The model checks that no mapping,
publication or POLL occurs and exactly one reap consumes the unexposed grant.

## DMA mapping observability

The owner candidate now builds standard FTRACE, TRACEPOINTS, TRACING and
EVENT_TRACING support. The running bring-up kernel had tracing disabled, which
prevented observing the DMA mapping involved in a physical scanout response
error. The `iommu:map` and `iommu:unmap` trace events provide kernel-derived
IOVA/backing observations without adding addresses to the owner userspace ABI.
Tracing remains inactive unless explicitly enabled through tracefs. This adds
no alternate allocator, publication, physical-address input or DMA bypass.

The first intended qualification is an allocation-only observation, with no
frame submission, followed by the existing guarded owner reap. A trace-enabled
candidate must be booted and its exact kernel notes verified before that test.
The two failed frame tests on the earlier scanout image are retained; tracing
support does not establish a fix or authorize repeated frame submissions.
