# DE25 Linux DMA ownership and display diagnostic

This module implements Linux-owned coherent storage, revocable grant mappings
and the `fes.fabric.de25-scanout` display lifecycle. Its production platform
probe returns `EOPNOTSUPP` in ordinary builds. The default-off
`FES_DE25_DMA_PLATFORM` built-in candidate connects a permanent device owner,
guarded transport and allocation control; it does not enable normal FES runtime
admission or qualify the physical stream/firewall. Nothing installs or loads
this module into the DE25 image or runtime.

The implementation has a separate ABI from ARMv7 `fes-window`. It does not map
a reserved physical window, use `/dev/mem`, invoke PL310 cache operations, or
accept a caller-provided physical/DMA address.

## Allocation and ABI version 3

The private constructor receives the actual DMA device and a driver-controlled
register transport. Its mandatory `acquire` callback must exclusively lease the
engine and retain context/MMIO/device-domain resources before the constructor
reads even the epoch or identity. A second allocation is refused while that
lease is held, including while the first engine is still unconfigured. The
matching `release` runs exactly once after storage and mapping references are
destroyed, or on a constructor error after successful acquisition. Acquisition
failure performs no register access and does not release another owner's lease.
The KUnit suite and default-off permanent owner candidate consume this
constructor. It sets the device's 32-bit coherent DMA mask, allocates one 8 MiB region through
`dma_alloc_attrs` with `DMA_ATTR_FORCE_CONTIGUOUS`, clears it, and maps it
with `dma_mmap_attrs` using that same attribute. Release passes the same attribute
to `dma_free_attrs`. The pinned IOMMU implementation uses contiguous backing
through this path, instead of a page array mapped by `vm_map_pages`. Allocation
can fail if suitable contiguous storage is unavailable; it does not fall back
to a mapping shape the driver cannot revoke. The strict I/O-PFN mapping checks
still apply. See [Linux DMA attributes](https://docs.kernel.org/core-api/dma-attributes.html#dma-attr-force-contiguous). CPU and DMA
addresses remain distinct kernel values. The complete allocation must fit the
32-bit DMA space and meet the generated grant alignment; low IOVAs remain valid.
Geometry comes from the generated C consumer of `fes.fabric.de25-scanout`:
two 4 MiB slots containing fixed 1280×720 BGRX8888 frames, stride 5120 bytes.

Each grant has a unique anonymous inode. `INFO` returns geometry, a nonzero
64-bit allocation generation, cached lifetime/frame state and the available
back slot, without addresses. `PUBLISH` accepts version 3, that generation, a
nonzero increasing 32-bit sequence, a slot and zero reserved bits. Private versions 1 and 2
are refused. Generation allocation saturates rather than wrapping;
sequence exhaustion requires revocation and a new allocation.

ABI 3 also reports the observed immutable 128-bit hardware build identity as
four words, least-significant first. Creation checks interface version 1.3 and
a nonzero build ID before allocating storage. Snapshot validation compares the
image identity with the original grant, including before and after CLEAR;
identity loss retains the uncertain exposure and provider lease. INFO remains
a cached observation. A cold POLL also obtains a fresh snapshot and checks the
unchanged unconfigured/drained tuple while observing DisplayReady, before any
submission; transmitter configuration need not be guessed or followed by a
fixed sleep. No CPU or DMA address is added to the ABI. The previous
INFO/POLL request sizes and legacy PUBLISH versions cannot select this ABI.

The `MODE` ioctl (`0x07`, 24 bytes) asks the bound scanout for 50 or 60 Hz, or
reads the requested and running rate with `refresh_hz` 0. It returns
`EOPNOTSUPP`, and writes nothing, on a bitstream without output modes, and
leaves the allocation, slots and sequences alone. ABI 3 is unchanged: an older
kernel answers `ENOTTY`.

The `EDID` ioctl (`0x08`, 272 bytes) returns the 256 bytes the bound scanout
last read from the display and how that reading ended: still reading, complete,
no EDID, or no acknowledge. The bytes are zero unless it is complete, always
belong to one reading, and are not checked. A bitstream that does not read the
EDID answers `EOPNOTSUPP`, an older kernel `ENOTTY`.

The independent version-1 `DIAGNOSTICS` ioctl (`0x05`, 48 bytes) is available
only on the grant descriptor. It accepts the current generation, version 1 and
zero reserved input; every other input field is ignored and overwritten. Its
cached output contains the original build ID, flags and three raw first-fault
words. `FES_DE25_DMA_DIAGNOSTICS_VALID` means that the observation was
authenticated, including a zero/no-fault observation. The separate hardware
state valid bit means a first underflow was captured. Zero flags and zero raw
words mean unavailable; they do not mean that no fault occurred. The existing
ABI version 3, 104-byte INFO and 24-byte PUBLISH layouts and ioctl numbers remain
unchanged. No owner-control query or new address-bearing field is added.

During an ordinary authenticated snapshot, the kernel reads the sticky state
first. If its valid bit is clear, it caches a canonical zero observation; if
set, the payload is immutable until CLEAR/reset and can be read consistently.
The first record can latch after the original 13 frozen words: it is bound to
the same grant by the subsequent build-ID, snapshot-serial, generation, DMA
and external epoch checks, rather than by equality with the older frozen
underflow count. The grant lock and exclusive backend lease exclude CLEAR.
Packing checks reject occupancy reserved bits, out-of-frame coordinates and
undefined index relations from the diagnostic cache without replacing the
original display/drain error. A trusted first record remains retained until
CLEAR, while detected identity loss invalidates it immediately. A failed CLEAR
may already have erased hardware, so the cache is invalidated before issuing
it. Successful checked CLEAR and a new allocation contain no old record.

DIAGNOSTICS takes only the grant lock and performs no backend access, even when
POLL/PUBLISH has marked the grant uncertain or revocation has started. This
preserves the original fault and ownership/lifetime rules; querying diagnostics
cannot acknowledge a frame, prove drain, repair or release an exposure. A
transport-only failure leaves the last authenticated observation cached.
KUnit exercises the actual ioctl copy path, no-access queries after faults,
request validation, latch/read interleaving, identity/reset invalidation,
CLEAR/new-grant isolation and malformed packing. These are off-board kernel
software checks, not physical root-cause or native MENU acceptance evidence.

Initially the logical front slot is zero and the first submission must use slot
one. The kernel constructs all grant, generation, sequence and slot register
writes, issues `dma_wmb`, orders those writes, pins the allocation, then submits.
The first SUBMIT configures and starts fetching the intended slot atomically.
There is one pending frame. Acceptance does not mean the frame was displayed,
and neither the previous front nor pending slot is available for reuse.

`POLL` requires version 3, the current allocation generation and zero reserved
bits. It obtains a frozen hardware snapshot: read the serial, issue SNAPSHOT,
order it, wait a bounded number of accesses for the serial to advance modulo
32 bits, read the frozen fields, and recheck the serial. It validates the full
64-bit generation, immutable DMA grant, accepted sequence, current/displayed
identities, pending slot and errors. Only the exact submitted sequence/slot
reported fully displayed, current, without pending or frame faults, releases
the previous front slot. `INFO` then reports that previous slot as the back
slot. Subsequent PUBLISH operations alternate slots while the allocation remains
exposed. INFO itself performs no register access and does not complete a frame.
A failed/contradictory snapshot prevents reuse and marks the grant uncertain.

The mapping covers the allocation, so the client must draw only into the
reported back slot and stop drawing it before PUBLISH. This ABI enforces slot
ownership at submission; it does not make individual front-slot PTEs read-only.
A complete frame acknowledgement never releases the allocation's DMA lifetime
pin: continuous refresh may still read the displayed slot.

## Mapping and transport boundaries

Shared, non-executable mappings may cover bounded portions of the grant. Only
an eager `VM_IO | VM_PFNMAP` mapping returned by the DMA API, with no mapper
fault handler, is accepted. Page-backed/`VM_MIXEDMAP` IOMMU mappings are refused:
page pins and aliases can outlive PTE revocation. The implementation does not
manufacture PFN flags or derive PFNs from a DMA address. Translation support
and revocable userspace mapping support are separate gates. The fresh mmap
callback clears the kernel's empty generic `vma_dummy_vm_ops` sentinel before
invoking the DMA API; real mapper-installed operations still cause refusal.

The private backend supplies a nonzero external reset epoch and bounded,
ordered `read32`, `write32` and `io_fence` operations. The private
`de25_dma_guard` transport implements `readl`/`writel` with explicit barriers and
checks local guard identity, version, timeout, epoch, idle status and sticky
faults before and after each endpoint access. A timed-out proxy's dummy zero is
an error, never endpoint evidence. A faulted context stays poisoned even if
registers later appear healthy. Endpoint operations cannot address the guard's
epoch/configuration window. Claiming a fresh guard writes its nonzero epoch
once and verifies it; it never overwrites or adopts an existing owner's epoch.

This transport is not yet wired to an admitted physical provider. Its caller
must supply a mapped, live system-clock guard window and retain the full
resource/reconfiguration lease for all calls. It cannot make an unconfigured
fabric or dead HPS/bridge/guard clock safe to probe. Epoch selection belongs to
the kernel loader's fresh-configuration lifecycle; it cannot assert old DMA
drained. No userspace or DT flag bypasses device/domain qualification.
A callback error after SUBMIT may already have
enabled DMA and retains exposure. Userspace cannot supply a drain proof.
Callbacks are private to the same kernel module. The provider must implement
real context/device/domain retention and prevent detach/reconfiguration for the
whole acquired lease, including uncertain exposure. `get_device` does not
retain devm resources or a detached translation domain; adding lease callbacks
alone does not qualify a physical provider. A constructor also refuses an
already configured engine; it never clears a previous owner's grant.

## Revocation and lifetime

`REVOKE` rejects future mappings and publications. It synchronizes past every
mmap callback that installed PTEs before its VMA was linked into the grant inode:
each mm was recorded under the grant lock, and revocation takes each mm's mmap
write lock without holding the grant lock. It then removes mappings through the
unique inode. Revoked mappings fault with SIGBUS; mmap cannot recreate them.
Only afterward does the kernel issue STOP and request frozen snapshots in a
bounded sleep loop. A delayed drain is polled up to twenty times while the
grant mutex remains held; only an incomplete drain after that bound returns
`EAGAIN`.

The proof must retain the old nonzero generation and immutable grant in the
same external epoch, report drained, have no running/pending work and zero
outstanding traffic. Incomplete drain after the retry bound returns `EAGAIN`;
callers can retry.
Frame fault state does not replace this drain proof. Reset's zero generation
cannot prove an old operation drained. After consuming the old proof, the owner
marks CLEAR in progress, issues CLEAR and verifies the empty, unconfigured,
drained state before the allocation becomes releasable and the engine can
accept a new grant. If verification fails after CLEAR, a retry accepts only
the pristine zero-generation state in the original epoch.

Exposed DMA holds an independent allocation reference and module pin alongside
the file, inode and device references. Errors, missing/changed epochs, failed
drain or failed cleanup retain these references and mark uncertainty. Final close
makes one stop/drain attempt; it cannot free uncertain exposed storage. The
private device owner can obtain an opaque, independently referenced grant handle
while its file is live, before passing the file to a client. The handle retains
the allocation and module after the last client closes. It lets the owner retry
the same revocation path without retaining or dereferencing a dead file. A
successful old-epoch drain and cleanup is still required. Dropping the handle
never discards the separate exposure pin, and does not revoke a live client.
The owner must release its own handle after recovery; successful drain does not
release the backend lease while storage references remain. This is a private
kernel API, not a new userspace recovery override.
No timeout, frame completion or client-close path declares outstanding traffic gone. Actual reset
recovery and device detach qualification remain future work.

## HPS window storage

The computer window (`fes.fabric.de25-hps-window`, window ABI 2; ABI 2 adds `OWNER_WINDOW_REAP`, so a runtime that reaps at Stop refuses an ABI 1 kernel at launch) takes its 256
MiB from the owner's `memory-region`: a `fes,de25-window-pool` reservation of
exactly one window, placed inside the F2SDRAM firewall's region 0 above the
vendor service buffer. It is neither `reusable` nor `no-map`.
- **Not reusable.** On Kit D25 a reusable 272 MiB `shared-dma-pool` failed
  every 256 MiB allocation on page migration (`cma_alloc_fail`, up to 2,570
  `pgmigrate_fail`, #2214).
- **Not no-map.** A `no-map` `shared-dma-pool` would be bound as the device's
  coherent pool, which `dma_alloc_attrs` hands out by physical address before
  the IOMMU path, and `dma_map_resource` would give the fabric an MMIO
  (Device-memory) SMMU mapping.
- **Not bound to the device.** The owner looks the reservation up; the
  scanout allocates from the global CMA, as before #2126.

Each window maps the pool as the DMA API maps a contiguous allocation for
this non-coherent device (`iommu_dma_alloc_pages`, `iommu_dma_mmap`):
1. an uncached kernel alias;
2. the linear alias cleaned and invalidated;
3. the device address through `dma_map_page` with the non-coherent protection;
4. user maps with the same `pgprot_dmacoherent` protection.

The pool is zeroed for every window. Release ends the mappings; the
reservation stays.

## Off-board kernel tests

The focused KUnit configuration includes `MMU`, `OF`, `KUNIT`, `CMA`, `DMA_CMA`,
32 MiB CMA, `FES_DE25_DMA=y` and `FES_DE25_DMA_KUNIT_TEST=y`. The runner builds a
separate pinned AArch64 test kernel; this is not the shipping kernel config.

The `fes-de25-dma` suite calls the actual allocator, file operations, DMA mmap
and release paths on a KUnit device using the kernel DMA API. A private scripted
register device exercises the same descriptor writes, serial handshake and
snapshot decoder used by the driver. Tests cover ordered first submission,
acceptance versus full-frame display, alternating slot reuse, contradictory
completion, frame faults, generation/reset mismatch, counter exhaustion,
bounded/unstable snapshots and failed-start/drain retention. VMA tests use a real
temporary mm and kernel uaccess for INFO/PUBLISH/POLL, revoke-before-stop,
post-revoke faults, contiguous PFNs across the full allocation, an offset alias
that sees the same storage and is revoked together, refused writable page pins,
denied remapping and the mmap-callback/VMA-link race. A forced mapper refusal
verifies a newly recorded `mm` reference is removed on the error path. Test hooks
compile out when the test config is off.

Lease cases additionally check refusal of a second unconfigured allocation,
missing ownership callbacks, failed acquisition before all register effects,
constructor-error unwinding and retention through uncertain drain. Successful
drain alone cannot release the backend while its allocation still exists.
The release observer verifies that storage destruction precedes lease release.

Guard cases exercise the real `readl`/`writel` path on kernel test RAM and a
scripted raw-register device for fault/reset interleavings. They cover missing
identity/timeout metadata, foreign or ignored epoch writes, pre-existing busy
state, post-access response faults, reset during reads and sticky software
poisoning. A constructor case connects the guarded transport through the
exclusive backend lease to the actual DMA allocator. These tests do not model
ARM Device-memory ordering, physical HPS bridge liveness or FPGA transactions;
the separate RTL/generated-interconnect tests cover their own proxy behavior.

These are kernel software checks with a scripted register device. They do not
emulate or qualify the DE25 fabric master, SMMU, firewall, DDR, clock crossing,
kernel boot, HDMI, runtime or interactive MENU. The separate RTL and generated
interconnect simulations cover their own artifacts. Loading against the board's
kernel additionally requires matching config and symbol-version evidence.

The test dependency lock selects the authenticated AArch64 SDK from image
producer `0da63d1044cc7ecf9908efba52af17b3e55e6271`, including C++ runtime
support. This changes the SDK hash, not the pinned vendor kernel or builder.

The [contiguous allocation and revocation record](../../../docs/validation/2026-10-31-de25-contiguous-dma/README.md)
retains all 17 passing AArch64 KUnit cases and the matching prepared-kernel
module build. Physical stream/domain and normal-kit admission remain open.

## Permanent device owner candidate

`FES_DE25_DMA_PLATFORM` defaults off and requires a built-in driver, IOMMU API
and OF overlays. It implements `/dev/fes-de25-scanout` (root only, also requiring
CAP_SYS_RAWIO): OWNER_ABI returns the positive ABI version (3), even before a
profile is ready, without MMIO or allocation. Clients require that exact value
before OWNER_ALLOC; an old kernel's ENOTTY must refuse before any legacy grant
is allocated. OWNER_ALLOC returns a CLOEXEC grant file, and OWNER_REAP revokes
its grant through the existing checked drain path before releasing the owner's
recovery handle. Existing client storage references still hold the resource
lease, even after a successful reap. A failed reap retains the handle and lease.
`OWNER_IDLE` is a read-only control request with no
argument. It returns zero only when the profile is ready and neither an active
allocation nor a storage/client/VMA lease remains; otherwise it returns
`EBUSY`, or `ENODEV` for an unready profile. It takes the allocation/owner locks
and performs no MMIO, allocation, revocation, REAP or lease acquisition.
In particular, successful REAP can still leave it busy until the last client's
descriptor and mapping are gone. This lets a serialized lifecycle distinguish
retained peer references before attempting overlay removal. The result is an
observation, not a reservation, DMA drain proof, configuration identity check
or permission to program. Existing maintenance serialization and the strict
overlay exclusion remain required. An older installed kernel returns `ENOTTY`;
callers must not interpret that as idle. The query has kernel software tests;
it is not yet installed or tested on the physical board.

`OWNER_INFO` copies the active owner's cached grant metadata, including the
original observed build ID and generation, without a grant descriptor. It
returns ENODATA if no active owner handle exists and is gated by the same root
CAP_SYS_RAWIO check. It takes no reference or hardware action and returns no
address. This permits a serialized restarting lifecycle to compare a retained
configuration with its own known record before considering checked recovery;
cached metadata alone authorizes neither adoption nor REAP. Unsupported or
mismatched observations must remain refused.

An abandoned handle can be reaped by a later owner-control connection.

The base device must be permanent, outside overlays, with exactly one 256-byte
control resource at the generated architectural base plus peripheral offset,
exactly one `iommus` entry with stream ID 13, and a translated DMA/DMA-FQ domain
whose group contains only this device. `fes,fpga-region` points to a permanent
root-level `fpga-region` with a direct `fpga-mgr` and a fixed bridge topology.
An absent `fpga-bridges` list is supported, matching the pinned Terasic Agilex5
base tree and SDM-managed configuration sequencing. SMMU, region, manager and bridge platform suppliers and their bound ancestors must be
built-in drivers with sysfs bind/unbind disabled. The owner also disables these
attributes. The built-in candidate also checks parent and transitive supplier
bindings through the pinned driver-core device-link API under SRCU. It includes
the pinned kernel's private driver-core header only for this built-in option;
ordinary module builds do not depend on non-exported core APIs. Unbound or
busy suppliers defer, and removable/dynamic suppliers are refused. This preserves
ordinary driver-core default-domain ownership and
prevents supported unbind/removal from dismantling resources under allocations.
The current kernel does not meet that supplier contract and remains refused;
there is no module parameter or DT waiver. Kernel-internal forceful teardown or
privileged out-of-band JTAG is outside this supported lifecycle.

Probe reserves/maps the control resource without reading the fabric. A priority
100 OF-overlay notifier runs before the stock FPGA-region notifier. PRE_APPLY
and PRE_REMOVE reject while any allocation lease remains, including an empty
engine, a closed client with uncertain drain, or revoked storage still held by a
client. Otherwise they mark the owner unavailable before bridges can be disabled
or devices detached, and retire the old guard. A later failure leaves it
unavailable. Ancestor overlays cannot mutate its permanent topology; per-image
bridge, manager, compatible, status and range overrides are refused. Dedicated image overlays target the region itself.

Only POST_APPLY of an overlay that programs firmware and describes a
`fes,de25-linux-dma-scanout` child constructs and claims a new guard. Fresh
nonzero epoch tokens do not wrap. Unknown configuration is never probed or
adopted. This compatible describes hardware, as other Linux device bindings do;
it is not artifact authentication. The supported runtime must construct the
overlay from its admitted package and matching bitstream. Device-tree metadata
cannot prove a wrong or unconfigured bridge safe to probe.

The owner tests call the actual allocation/reap and notification paths with
scripted guard/endpoint registers and a test device. Positive lifecycle cases
apply/remove real compiled OF overlays through registered priority-100 owner and
priority-zero modeled programmer notifiers. They use the actual control ioctl
callback, private descriptor table, CLOEXEC bit, file references and final close.
Two full cycles require fresh guard epochs and allocation generations. Actual
removal is refused before later notifiers or node detachment while storage is
live, including uncertain drain after the last client closes. Failure cases
reject incomplete programming and wrong guard identity, clean up the actual
changeset and then admit a fresh configuration. Control rejection checks include
actual credentials without CAP_SYS_RAWIO, unknown commands and nonzero arguments.

These fixtures bypass physical binding only in KUnit. The programmer simulates
firmware completion/reset; it does not call the SDM manager or load an RBF.
Control tests enter the real ioctl callback, not a userspace /dev open or ioctl
syscall. No domain, stream, permanent supplier binding, physical clock/bridge or
board lifecycle is qualified. Still required before activation: admitted
loader/package and syscall integration, matching boot/rootfs, concurrency and
physical acceptance of the prepared kernel/base tree.

## Static expansion startup candidate

The default-off `FES_DE25_STATIC_EXPANSION` candidate handles one initial
persona before display allocation. A full base overlay declares a
`fes,de25-linux-static-expansion` marker and introduces the direct
`fes-expansion` child FPGA region without firmware. The owner remains
unavailable and creates no guard epoch or DMA grant at that point. A separate
partial-configuration overlay targets that child. Only its completed
`POST_APPLY` may claim the ordinary scanout guard and admit allocation.
The matched development kernel compiles dynamic debug. With the
`de25_dma_static.h` sites explicitly enabled, guard-claim entry and return
messages bracket the first register accesses after programming; they add no
probe or recovery operation. See the [kernel diagnostic query](../de25-platform/README.md).

A failed initial persona attempt remains unavailable. Removing a completed
persona does not permit another selection: expansion changes require another
full base load on the next launch. Existing lease exclusion, uncertain-load
retention, supplier protections and the allocation ABI remain in force. The
ordinary scanout profile retains its existing behavior. A runtime qualification
build with `ENABLE_DE25_STATIC=1` admits sealed format5 packages and uses the
owned two-image startup programmer. It requires a matched running-kernel
receipt declaring `de25-cold-persona-retained-v1`; neither a build flag nor
package metadata substitutes for that kernel contract. Normal runtime builds
omit the capability and refuse the static profile.

The ordinary-core native trial does not accept physical partial reconfiguration.
Qualified static package/partial-asset publication, board clock/bridge checks
and exact-artifact empty/16K startup acceptance remain required. Building this
source selects or deploys no kernel image.

The ordinary `scripts/de25_kernel_test.py run` keeps this option disabled and
requires the actual OF refusal test plus the existing owner/lifetime cases.
Use a separate output with `--static-expansion` to enable and require all five
initial-persona lifecycle cases instead. Both modes verify the final kernel
configuration and refuse missing, skipped or substituted cases. The fixtures
retain the ordinary runtime's fixed 30-second configuration-completion budget;
other timeout overrides are rejected. These tests model firmware completion,
not SDM programming or physical PR.

Scanout1.3 companion: RETIREMENT is a96-byte version1 read-only
query on an already owned grant FD. ENODATA is required until STOP/drain,
same hidden epoch/build/window checks, CLEAR and cold confirmation all succeed.
The immutable returned tuple is the pre-CLEAR status/error/underflow/publication
observation, including draining faults; it is never the last healthy POLL or
the cleared state. No new MMIO or reference/mapping action occurs on query.
The runtime must reject missing/old/malformed/error-bearing receipts before
configuration-timeout cancellation/reopen. ABI3 and existing ioctl sizes stay
unchanged. This display-allocation evidence is not an SDM failed-transfer or
global reset fence. Exact1.3 admission requires regenerated consumers and this rebuilt kernel;
offboard proof does not establish native hotplug acceptance.
