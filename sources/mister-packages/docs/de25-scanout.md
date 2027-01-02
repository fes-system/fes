# DE25 allocated-buffer scanout

`fes.fabric.de25-scanout` 1.3 is a disabled-by-default two-slot diagnostic
endpoint. It supplies no runtime profile, Linux resource, DMA stream binding,
firewall permission or firmware/hardware acceptance. Its relative lightweight
offset is `0x10200`, span 128 bytes; the architectural CPU candidate
`0x20010200` remains unadmitted. The mailbox and read-only probe are separate.

The allocation is one kernel-owned 8 MiB DMA grant containing two 4 MiB slots,
1280×720 BGRX8888, stride 5120 and 3,686,400 visible bytes. The 64-bit DMA base
must fit the configured 32-bit bus, be 32-byte aligned and end at most `2^32`.
The span must be exactly 8 MiB. These are DMA bus/IOVA bounds, not proof of
physical backing or an identity mapping. Generation is nonzero 64-bit;
sequences are nonzero 32-bit and increase without wrapping inside a generation.

The 128-bit build identity comes from the retained functional source closure
and selected HPS-first/Linux-DMA profile, independently of checkout path or a
documentation-only commit. The builder sets the actual Platform Designer HDL
parameter and verifies its generated value against the retained inputs. The
value is also recorded beside the RBF digest; those are distinct identities.
Unbound HDL defaults to zero, which the Linux owner refuses before allocating
storage. Interface version 1.3 is exact: the matching kernel refuses older
endpoints before accessing their contract. Version1.2 introduced the retained
first-underflow registers; version1.3 separates transmitter configuration
visibility from clock/epoch transport readiness and requires a complete newly
visible frame before display completion. These definitions grant no physical
MENU or hardware/timing acceptance. The producer,
kernel and runtime must be rebuilt together; an older bitstream does not gain
these fields by using a newer software bundle.

The runtime has a generated C++ consumer of these constants. Its Linux UAPI
consumer is copied from the canonical kernel header by `make generate` and
byte-checked by `make check`; it is not a separately maintained ioctl layout.
The internal MENU adapter is not a production profile or factory admission.

## Commands and slot ownership

SUBMIT (`1`) snapshots the staged descriptor. The first submit requires a
drained, fault-free endpoint, captures the immutable grant/generation and
submits slot 1 before enabling any fetch. Initial displayed slot is 0 with
sequence 0; the allocation is cleared by its kernel owner. Later submissions
must preserve the complete grant/generation, use a sequence greater than the
last accepted sequence, have no existing pending submission, and select the
slot other than the last fully displayed slot.

Accepted sequence acknowledges the command. Current sequence/slot describe the
frame selected for scanout. Under standalone DE25 MENU (`COMPLETE_FRAME_ACK=0`),
displayed sequence/slot acknowledge early back-slot handoff once `FETCH ->
DISPLAY` latches active scan cleanly (`presentable` and error/underflow free),
allowing full-rate (60 or 50 Hz) tear-free double-buffered flips on the two-slot grant while
still fencing every active pixel against underflow or memory error (`COMPLETE_FRAME_ACK=1`
retains end-of-frame acknowledgement where selected).
There is one pending submission. The previous slot becomes reusable only when
accepted, current and displayed identities agree with that pending submission
and Pending is clear. Reading accepted identity alone never releases a slot.
The single writable 8 MiB client mapping does not enforce per-slot write leases;
clients must draw only into the reported back slot and stop writing at publish.

MODE720P60 (`16`) and MODE720P50 (`32`) pick the 720p output rate. Both rasters are
1280×720 at 74.25 MHz with 750 lines; 50 Hz (VIC 19) only widens the horizontal
front porch from 110 to 440 pixels, 1650 to 1980 per line. Where 1080p is
enabled (`ENABLE_1080P=1`), MODE1080P60 (`64`, VIC 16, 2200×1125 at 148.5 MHz)
and MODE1080P50 (`128`, VIC 31, 2640×1125 at 148.5 MHz) select 1920×1080
BGRX8888 scanout (stride 7680, 8,294,400 visible bytes per 8 MiB slot in a
16 MiB two-slot grant; an 8 MiB grant continues to serve two-slot 720p60/50 and
slot-0-only 1080p within its 8 MiB bound). The request is taken
at the next frame boundary whether or not a frame is being fetched, and changes
no grant, slot, sequence or error. It survives STOP and CLEAR; a new
configuration of the FPGA starts at 720p60.

Reading `0c` returns the output mode: bit 31 set where the scanout has these
commands, bit 0 the requested and bit 1 the running rate (set for 50 Hz). Bit
29 (`0x20000000`) is set where 1080p60/50 modes are offered, with bit 2 reporting
requested 1080p and bit 3 reporting active 1080p (writing a bare 720p command
without bit 29 hides bits 29/3/2 until CLEAR or a 1080p-tagged mode command so
older 720p-only drivers observe the legacy bitmask). An
older 1.3 scanout reads zero there and latches a command fault on unknown
commands, so an owner must see bit 31 (and bit 29 for 1080p) before writing one. The version stays 1.3
because owners check it exactly and nothing else changed. Bit 30 is set by a
guard that has the display EDID registers below.

STOP (`2`) stops new fetches, holds presented requests stable through acceptance
and drains all accepted responses. It clears uncompleted pending state but
retains grant/generation and sequence readbacks for ownership proof. Drained
requires no held request, outstanding response or queued reader data and a
quiesced video engine. A missing response cannot time out into Drained.

CLEAR (`4`) is legal only after actual drain. It invalidates the configured
grant/generation and resets local reader/video state; it never resets either
clock-crossing bridge. Successful kernel retirement first checks the old
generation's drained snapshot, then clears and verifies the empty endpoint.
A constructor cannot clear an unknown configured engine to claim ownership.

SNAPSHOT (`8`) freezes all snapshot registers in one pixel-clock observation
and increments SnapshotSerial modulo `2^32`. No other command modifies frozen
registers or the serial. Software reads the old serial, orders the snapshot
write, waits for the exact next serial, reads frozen fields and checks the
serial again. One exclusive controller serializes these operations. Snapshot
can observe the state before a same-edge frame event; every field still belongs
to the same observation. Other command combinations fault and stop new fetches.

DisplayReady reports the board shell's registered HDMI visibility, after its
configuration-complete result crosses through a registered source and the
system/pixel synchronizers. It is observable while scanout is disabled; waiting
for it never resets a live bridge. Transmitter configuration loss alone blanks
presentation while the clock/epoch-qualified reader and grant remain active.
It neither completes the pending submission nor latches Display. Restoring
visibility requires a whole new visible frame before acknowledgement. Loss of
the independent transport qualification remains fatal Display (0x80); clock,
visibility/epoch, memory response and underflow fault guards remain strict.
Readiness never proves STOP/drain or retires outstanding memory traffic.

## Register layout

Generated C/Verilog constants are authoritative. Offsets are bytes, registers
are 32 bits, staged writes honor byte enables, unused reads return zero (including `0c` on a scanout without output modes) and
read-only writes have no effect.

| Offset | Register |
| --- | --- |
| `00`, `04` | Identity `0x44325343`, version `0x00010003` |
| `08`, `0c` | Live status, command (reads the output mode) |
| `10`, `14`, `18` | Staged DMA base low/high, allocation span |
| `1c`, `20`, `24`, `28` | Staged generation low/high, sequence, slot |
| `2c` | Snapshot serial |
| `30`, `34`, `38` | Frozen status, generation low/high |
| `3c`, `40`, `44` | Frozen accepted, displayed and current sequence |
| `48` | Frozen slots: current bit 0, displayed bit 8, pending bit 16 |
| `4c`, `50`, `54` | Frozen errors, underflows, conservative outstanding beats |
| `58`, `5c`, `60` | Frozen active DMA base low/high and allocation span |
| `64`, `68`, `6c`, `70` | Immutable 128-bit build identity, least-significant word first |
| `74`, `78`, `7c` | Sticky first-underflow state, occupancy and maximum gaps |

Status bits are Configured `1`, Running `2`, Pending `4`, Drained `8`, Fault
`16`, ClockFault `32`, DisplayReady `64`. Error bits are Descriptor `1`, Command `2`, Response
`4`, Underflow `8`, Clock `16`, Sequence `32`, UnexpectedResponse `64`, Display `128`.
Ordinary read errors and underflow stop and drain without successful display
completion. An unexpected response breaks ownership accounting: it is terminal,
never reports Drained and cannot be cleared locally. The outstanding count
includes a presented but unaccepted burst, so it cannot hide stalled traffic.

## First-underflow observation

The three read-only diagnostic words latch together on the existing first
missed active pixel: `de && armed && running && !pixel_matches`. They preserve
the pre-edge reader/video state before cancellation empties the FIFO and drains
the accepted traffic. They neither authorize a displayed-frame acknowledgement
nor change the underflow, stop, drain or ownership rules.

| Word | Bits | Meaning |
| --- | --- | --- |
| State | 31 | Record valid |
| State | 30:20, 19:10 | Horizontal and vertical active-pixel coordinates |
| State | 9:8 | Video state: DRAIN=0, START=1, FETCH=2, DISPLAY=3 |
| State | 7 | Reader pixel valid |
| State | 6:5 | Reader index relative to raster: less=0, equal=1, greater=2; 3 is invalid |
| State | 4, 3, 2 | Read, waitrequest and response-valid at capture |
| State | 1:0 | Raw memory response, meaningful when response-valid is set |
| Occupancy | 11:0 | FIFO beat count, including the front beat |
| Occupancy | 20:12 | Accepted outstanding beats, excluding a held unaccepted command |
| Occupancy | 22:21 | Reader pixel lane |
| Occupancy | 31:23 | Reserved zero |
| Gaps | 15:0 | Maximum consecutive pending-response gap in pixel-clock edges |
| Gaps | 31:16 | Maximum consecutive held-command age in pixel-clock edges |

Gap observers restart on reset or an actual new fetch start. A pending-response
gap grows only while accepted outstanding credit is nonzero and no response is
valid. Command age grows only while read and waitrequest are both asserted.
Each maximum includes the capture edge and saturates at 65535. These measure
the pixel-domain interface; they do not identify a DDR, AXI, SMMU or crossing
failure by themselves. An acceptance on the capture edge is represented by the
read/waitrequest flags; occupancy is the pre-edge value.

Only the first record is retained. STOP, late responses, drain, SNAPSHOT,
read-only writes and later raster activity do not overwrite it. Legal drained
CLEAR and cold/configuration reset erase it. Illegal CLEAR preserves it and
retains the existing command fault. The original snapshot serial and thirteen
frozen words are unchanged. A single owner excludes CLEAR/reset while reading
State first: if Valid is clear there is no record; if set, the other two words
are stable. A reset or identity change invalidates that observation.

The Linux owner caches an authenticated observation against the allocation's
generation and build ID before reporting a failed poll. A separate versioned
DIAGNOSTICS ioctl returns that cache without MMIO, including after uncertainty.
It leaves the existing ABI3 INFO, POLL and PUBLISH layouts unchanged. Runtime
error reporting may append the decoded record to the original failure; it
cannot adopt the failed frame or relax retirement. New RTL still requires fresh
source-bound generation, timing and physical acceptance.

## System-clock control guard

The CPU-facing control window is 256 bytes. Its lower 128 bytes forward to the
pixel endpoint ABI 1.3; the upper half implements a distinct guard
identity/version on the 100 MHz peripheral clock. The guard uses the inherited
peripheral reset, so its release does not wait for pixel PLL lock.

| Offset | Guard register |
| --- | --- |
| `80`, `84` | Identity `0x44324744`, version `0x00010000` |
| `88`, `8c` | Live status, sticky faults |
| `90` | Nonzero 32-bit software epoch, write once until peripheral reset |
| `94` | Timeout bound in system cycles (100,000) |
| `98` | EDID status; a write selects the byte offset that `9c` reads |
| `9c` | Four EDID bytes at the selected offset, first byte lowest |

The EDID registers exist only where command readback bit 30 is set; any other
guard takes the access as a fault. The FPGA reads the display's first 256 EDID
bytes over the HDMI transmitter's I2C bus after configuration and after each
hotplug. Status bits 7:0 are the result: `0` reading, `1` complete, `2` the
display gave no EDID, `3` the transmitter did not acknowledge. Bit 31 is set
only with a complete result. Bits 15:8 count readings, so equal status before
and after copying means the bytes belong together. Nothing is checked here:
the reader verifies the header, checksums and extension count.

Status bits are Poisoned `1`, Pending downstream transaction `2`, Accepted
by downstream `4`, EpochSet `8`. Fault bits are Timeout `1`, downstream
Response error `2`, UnexpectedResponse `4`, invalid Access `8`. Reads/writes
must be aligned full words; other accesses poison without forwarding. Only the
EDID offset and the epoch are writable locally, the epoch exactly once with a
nonzero value; local fault/status
has no clear command. Epoch is an exclusive kernel owner's identity marker,
not proof of endpoint reset, DMA drain, domain lifetime or allocation ownership.
A new owner must refuse a nonzero preexisting epoch; reuse/wrap is forbidden.

Every accepted endpoint transaction receives a CPU completion within the selected
system-cycle bound. A valid downstream response on the deadline wins over timeout.
Missing acceptance, missing response, transport errors or malformed responses latch
permanent poison. The CPU sees OKAY and zero data on failure rather than an external
bus abort. A driver must check guard identity, epoch and faults before and after
ordered endpoint I/O; zero data must never stand in for endpoint success. Local
reads complete on the next system clock, subject only to a previously accepted
CPU transaction's bounded completion. Bus waitrequest serializes CPU transactions.

Timeout does not cancel a downstream request: address, data, byte enables and
read/write remain stable until acceptance. A late response retires the downstream
transaction without another CPU response, while poison remains. All subsequent
endpoint requests receive bounded dummy responses and cannot reach the crossing.
An unexpected response cannot discharge the pending transaction unless it matches
its accepted command kind. No local operation resets the crossing, manufactures
Drained, frees memory or permits replay. Physical DMA uncertainty still requires
retaining grants and their device/domain resources. The bound assumes a running
system clock and peripheral bus; it does not cover a stopped system oscillator,
asserted system reset or board reconfiguration. Those remain separate lifecycle
gates. The guard is not yet physically qualified or admitted by a kernel backend.

## Clock and reset boundary

Registers, video and reader share the 74.25 MHz pixel clock. Two explicit
Platform Designer bridges cross ordered 32-bit controls from 100 MHz and
128-bit reads/responses to the 100 MHz memory adapter. Memory bursts have at
most sixty-four 16-byte beats and split at 4 KiB boundaries. The board reader
reserves at most 511 accepted or held beats against its 512-beat crossing
response FIFO, with a separate 2,048-beat local pixel FIFO. The existing
nine-bit outstanding snapshot and diagnostic fields cover the entire bound;
512 is never admitted or truncated to zero. Two-bit response
errors cross with their data. The generated IP owns FIFO crossing constraints;
broad clock-group or false-path exceptions must not bypass them.

Both sides of each bridge use a common cold/configuration reset, with
domain-local release. Startup waits for qualified pixel lock once. Later pixel
PLL loss blanks outputs and latches a fault without resetting bridge FIFOs or
reader accounting. STOP remains incomplete while the pixel clock is stopped;
on recovery the retained requests/responses drain. ClockFault stays sticky
until cold reset and cannot be cleared into a new lease.

Forced reset erases accounting and generation. Empty state after reset does
not prove that traffic from the preceding generation disappeared. The kernel
requires the original external epoch, grant/generation and drained snapshot;
unreadable or changed state retains the allocation. Actual accessors also need
bounded failures when the pixel-clock register endpoint is unavailable. No
physical MMIO accessor or DE25 device binding is admitted by this work.

The global HPS warm-reset gate remains separate: other JTAG masters and
HPS-origin traffic still need fencing, and HPS reset can progress on timeout.
Local scanout drain cannot justify global warm ACK or hardware recovery.

## Explicit Linux SMMU build selection

The generated stream ID is 13 (outside the selected vendor PSS IDs), with
SID in raw F2SDRAM AXI address USER bits 24:9 and nonsecure SECSID bit 8 clear. The lower
8-bit vendor USER attributes remain 0xE0, giving address USER 0x0001AE0.
These additive build constants do not change the endpoint register ABI.
The opt-in FPGA recipe enables HPS SMMU port exposure and verifies the actual
25-bit generated adapter/HPS path. It does not create a kernel device or
assert that firmware translation has been enabled. The Linux-DMA recipe removes
the diagnostic probe and external memory-debug master/window, and verifies
exactly one generated master into the adapter and one adapter route into HPS.
The separate maintenance recipe retains the diagnostic paths. A sole generated
scanout path is not proof of physical isolation, translation, Linux domain or
global reset lifetime. Physical allocation, translation, bounded control access,
drain and reset qualification remain required.

The raw port packing comes from the installed Quartus Pro 26.3 HPS parameter
`f2sdram_SMMU` in `ip/altera/intel_hps/sm/common/parameters_data.tcl`.
The ACE5-Lite translator CSR table uses a different layout and cannot define
this raw port. The [correction and physical diagnostic](../../../docs/validation/2026-11-01-de25-raw-smmu-layout/README.md)
retain the installed primary-source identity, failed old encoding and recovery
boundaries.

## MENU package binding

`de25-linux-menu-v1` pairs application1.0 with the exact required interfaces
`fes.video.fixed-720p60`1.0, `fes.video.menu-display`1.0 and this fabric1.3.
The source-derived BUILD_ID must match the selected package before exposure.
The runtime uses one ABI3 kernel allocation and two observed initial black
frames, then grants coherent frame slots with explicit per-frame mapping
agreement. This binding declares no physical address, boot-latched HPS DDR
layout, blitter or retained session plane. A registry row or software/model
result does not qualify native MENU or remove physical/reset/timing gates.

The matching ABI3 kernel also exposes a96-byte version1 RETIREMENT ioctl on
the owned grant FD. It caches the authenticated pre-CLEAR tuple only after
successful STOP/drain, CLEAR and same-epoch/build cold confirmation. Queries
perform no MMIO or lifecycle change. INFO104, PUBLISH24 and DIAGNOSTICS48 stay
unchanged. A configuration-only software deadline may discard an unacknowledged
submission only after this exact zero-error receipt, close/OWNER_IDLE and GP
cold confirmation. It never fabricates completion or reuses uncertain storage.
Missing/old kernels and every mismatch fail closed; this is no global SDM or
reset fence. Release needs new producer, kernel and software identities and
physical qualification.
