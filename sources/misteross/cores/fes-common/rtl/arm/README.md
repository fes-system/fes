# FES ARM

`fes_arm.sv` is an original, synthesizable, little-endian integer processor
for ARM and Thumb code. It uses a single clock and a shared instruction and
data bus. Its multicycle schedule is independent of the pipeline and bus
timings of a particular ARM chip.

## Interface

- `reset` is synchronous and takes priority over `ce`. On reset, general
  registers and saved status words clear, the CPU enters supervisor mode
  with IRQ and FIQ masked, and `reset_pc[0]` selects Thumb. The instruction
  address rounds down to the selected instruction size.
- `pc` is the current fetch or execute address. It advances to the sequential
  successor while data accesses are pending. A load into PC can redirect it.
  `thumb` reports the current instruction set.
- A word-aligned request completes on the rising edge with `ce`, `valid`
  and `ready` high. The CPU holds all request fields through waits and pauses.
  `fetch` marks instruction requests. Reads use `wstrb == 0` and take the
  full `rdata` word, including for a single Thumb halfword. Writes use byte
  enables, with bit 0 selecting `wdata[7:0]` at the lowest address.
- `lock_next` is high only during the read request of SWP or SWPB, including
  any waits or pauses. On accepting that read, the arbiter must keep the port
  for the following write to the same aligned address. The write has
  `lock_next` low. Release the reservation when the write completes or on
  reset. Other masters, including DMA, must not interleave these transfers.
- `irq` and `fiq` are synchronous active-high levels. Hold the request
  through the next fetch. FIQ takes priority. An interrupted fetch is
  discarded after it completes. Interrupts cannot split a block transfer.
- An undefined instruction vectors to offset 4 and pulses `fault` for one
  clock. `fault_op` retains that instruction, zero-extended for Thumb.
  SWI vectors to offset 8. The wrapper supplies any vector code and memory.

## Profiles and limits

Both profiles implement ARMv4T integer data processing, shifts, conditions,
multiply and long multiply, single and block transfers, signed loads, swap,
branches and Thumb interworking. They include banked registers, CPSR/SPSR
access, IRQ, FIQ, software interrupts and exception return.

`ARMV5=1` adds BLX, load-to-PC interworking, CLZ, saturating arithmetic,
signed DSP multiplies, doubleword transfers and BKPT. The CP15 subset
provides ARM946E-S identification values, control and configuration
storage, high vectors and wait for interrupt. `cp15_control` starts at
`0x78` with low vectors. `cp15_dtcm` and `cp15_itcm` start at zero and
expose c9,c1,0 and c9,c1,1. The wrapper owns TCM storage and mapping.
The three outputs stay zero on the default profile.

There are no caches, protection checks, external abort inputs, debug port,
floating point or big-endian operation. Cache maintenance has no data
effect. Unsupported CP15 settings have no corresponding hardware effects.
Unpredictable encodings, chip-specific timing and full ISA conformance
remain unqualified.

## Test

From this directory run `make -C ../../sim/arm test`. The two directories
can be copied as `rtl/arm` and `sim/arm` into an otherwise empty tree.
Set `VERILATOR` or `BUILD` to override the simulator or output directory.
The C++17 bench injects instructions through the fetch bus and checks
results with guest stores. It exercises arithmetic against an independent
integer model, transfer ordering and byte lanes, interworking, interrupts,
CP15 and reset with varied clock enables and wait states.

Hardware references include the
[Arm instruction set tables](https://support.arm.com/documentation/ddi0406/b/Appendices/ARMv4-and-ARMv5-Differences/Instruction-set-support/ARM-instruction-set-support),
[ARM946E-S Technical Reference Manual](https://documentation-service.arm.com/static/5e8e3ee588295d1e18d3aa82)
and [GBATEK ARM CPU reference](https://problemkaputt.de/gbatek.htm).
