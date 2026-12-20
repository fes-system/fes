# DE25 RAM Tester integration boundary

The [three-memory diagnostic](../../sources/misteross/boards/de25nano/ramtest/README.md)
is a source-build lane for the DE25-Nano SCS board with Quartus Pro 26.3.
It is separate from the existing DE10 `fes.ramtest` package and is not installed
by an image, userspace bundle or catalog selection. Its shared
[`kind: fabric` definition](../../sources/mister-packages/packages/fabric/fes_fabric_de25_ramtest.yaml)
generates only the diagnostic RTL/C++ constants; it grants no runtime ABI,
Linux device binding or physical memory ownership.

The board has two independent 1 GiB LPDDR4 banks and 128 MiB board SDRAM.
HPS bank A uses the preserved vendor HPS/EMIF/F2SDRAM design. FPGA bank B uses
the pinned Terasic RTL example's B EMIF, original memory/PHY settings,
calibration helper and pin mapping. The custom fixed-50-MHz SDRAM controller
addresses both 64 MiB chip selects through the board's 16-bit data interface.
Separate register blocks identify each channel and report geometry, clocks,
build identity, errors and timing counters. No DE10 address map or addon
memory assumptions enter this design.

HPS DDR is shared with Linux. A physical bank's size is never permission to
scan it. An HPS test must eventually obtain a device-specific kernel allocation,
use its actual DMA address and validated fabric translation/security path, and
retain allocation/device/domain ownership through completion or proven drain.
No physical HPS binding exists in this diagnostic. The board top disables its
destructive engine with low calibration/ready inputs, and the JTAG controller
refuses every HPS write. It permits destructive tests only on FPGA B and SDRAM,
after verifying all endpoint identities and the exact 128-bit build ID.

STOP prevents further work and retires accepted transactions when the memory
returns them. It does not cancel an accepted transaction. Host or engine
timeouts, clock loss and resets cannot substitute for drain. The HPS warm-reset
acknowledgement remains inactive; this lane supplies no global safe-reset
protocol. Unknown ownership after a reset or missing response requires external
recovery rather than reusing an allocation or starting another diagnostic.

Frozen source preparation and host RTL tests are software evidence. Real IP
generation, controller/route verification, fitting and complete timing/DRC
reports provide distinct compiler evidence. Neither class establishes physical
board voltage/pin qualification, calibration, boot-handoff pairing, DRAM
reliability or Linux admission. Any later runtime/package integration must
add its actual consumer and corresponding deployment/HIL requirement; the
current dedicated definition remains classified as a standalone diagnostic.

## Managed board-SDRAM test

The separate `fes.ramtest` DE25 producer uses the managed computer shell and
its existing kernel-owned display allocation. It runs the diagnostic scan
engine over the 128 MiB board SDRAM four times (the first error ends the run), then renders the scoped result and
marks both LPDDR banks untested. Host capture analysis reads the screen's text
with the tester's own font and requires a RUNNING frame followed by two stable PASS
frames on the same active host session, flight, target and runtime incarnation; it does not infer
LPDDR or analogue acceptance. Execution Hold waits
for accepted SDRAM traffic to drain before the mailbox acknowledges it.
A missing response does not prove drain. No new HPS DDR tester master, DMA
grant, ABI, reset waiver or raw JTAG route is introduced. See the [managed
test](../../sources/misteross/boards/de25nano/ramtest_managed/README.md).
Its sweep models first measure the read window per kit. They move the capture
clock through the PLL's reconfiguration bus and show the eye on the screen. By
the owner's decision, they leave only the DQ read inputs untimed (see the
managed test's README). The producer still requires full timing and seal
evidence and exact-artifact hardware testing. Full #2250 three-bank integration remains open.
