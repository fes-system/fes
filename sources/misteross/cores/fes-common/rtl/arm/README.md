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

## Register file

The 30 physical registers use a single write port and four clocked read
ports. FETCH selects the banked slots for Rm, Rs, Rn and Rd alongside
Thumb expansion. The same edge captures R15 with the instruction's
pipeline bias, including the extra word for ARM stores and register
shifts. This keeps PC addition out of the shifter path without adding a
cycle. Thumb long branches use the Rd port to read LR. A block
store uses that port in EXEC for its first word and on each accepted beat
for the next word. A stalled store keeps its data. Each reset clears a
validity mask, so unwritten registers read as zero even when memory
retains data from a previous run.

The register shifter uses the low byte of Rs and bypasses the shift
when that register is unwritten. Forwarded values take precedence.
Only five bits drive the shift distance. The upper three bits select
the large-count cases. Logical right, arithmetic right and rotate right
share a shifter with zero, sign or wraparound fill.

A multiply captures its product and addend in EXEC. One additional enabled
clock performs accumulation, flag updates and writeback with the bus idle.
A long multiply writes its high half on that clock. The low half commits
on the next enabled FETCH edge. A block transfer with writeback similarly commits
the base on FETCH after the last beat. When an operand reads the same
slot, the pending value supplies it in EXEC. The RAM output on that
collision is unused. Block stores never write the register file while
selecting their data.

On a fetch wait the pending result commits once. If an interrupt discards
that fetch, the result still commits and the exception link register takes
the next FETCH edge. Pausing preserves the pending result and reset cancels
it. The second destination costs no additional clock.

## Profiles and limits

Both profiles implement ARMv4T integer data processing, shifts, conditions,
multiply and long multiply, single and block transfers, signed loads, swap,
branches and Thumb interworking. They include banked registers, CPSR/SPSR
access, IRQ, FIQ, software interrupts and exception return.

`ARMV5=1` adds BLX, load-to-PC interworking, CLZ, saturating arithmetic,
signed DSP multiplies, doubleword transfers and BKPT. The CP15 subset
provides ARM946E-S identification values, control and configuration
storage, high vectors and wait for interrupt. `cp15_control` starts at
`0x78` with low vectors and both TCMs disabled. Writes to `c1,c0,0`
update only mask `0x000ff085`. Bits 6 through 3 always read as ones and
all other reserved bits read as zeros. Bit 15 disables instruction-set
exchange on loads to PC, including Thumb POP. The default ARMv4T
profile has no CP15 and holds all three configuration outputs at zero.

Privileged CP15 transfers on ARMv5TE store configuration for eight
regions. Register c2 holds two eight-bit cacheability maps, one each for
data and instructions. Register c3 holds the eight bufferability bits.
Each c6 descriptor retains its base in bits 31–12, size in 5–1 and
enable in bit 0. Reserved bits read as zero.

Register c5 has two views of the same access permissions on each side.
The extended forms (opcode 2 or 3) use four bits per region. The
standard forms (opcode 0 or 1) pack the low two bits of each field into
bits 15–0 and clear the upper two bits of every field on write. Even
opcodes select data and odd opcodes select instructions. See the
[ARM946E-S manual, sections 2.3.8–9](https://documentation-service.arm.com/static/5e8e3ee588295d1e18d3aa82#page=45)
and [GBATEK register layouts](https://mgba-emu.github.io/gbatek/#c2c00---cachability-bits-for-dataunified-protection-region-rw).
These registers support configuration readback only. They do not
restrict memory accesses.

On ARMv5TE, privileged MRC and MCR instructions access these c9 registers.
Writes retain the masked bits. Reserved bits read as zero.

| CRn, CRm, opcode 2 | Register | Reset | Write mask |
| --- | --- | --- | --- |
| `c9,c0,0` | Data cache lockdown | 0 | `0x80000003` |
| `c9,c0,1` | Instruction cache lockdown | 0 | `0x80000003` |
| `c9,c1,0` | `cp15_dtcm` | `0x0a` | `0xfffff03e` |
| `c9,c1,1` | `cp15_itcm` | `0x0c` | `0x0000003e` |

TCM sizes reset to the 16 KiB data and 32 KiB instruction capacities
reported by `c0,c0,2`. Bits 5 through 1 encode the shift count for a
512-byte base size. ITCM has a fixed base of zero. The wrapper owns
storage and mapping. Software must align the DTCM base and choose a
valid size. The core does not check these constraints. Cache lockdown
only stores the load flag and segment index for readback.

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
CP15 and reset with varied clock enables and wait states. Paired write
tests place an immediate consumer, interrupt or reset after a multiply
or block load. They check the first vector instruction and banked values
on return.

Reset tests start ARM at a word boundary and Thumb in either half
of a word, including an entry with bit 1 set in each mode. The
[halfword load tests](https://mgba-emu.github.io/gbatek/#mis-aligned-ldrhldrsh-does-or-does-not-do-strange-things)
check all four byte offsets with positive and negative values. On odd
addresses ARM7 rotates the zero-extended halfword right by eight bits
for `LDRH` and sign-extends the addressed byte for `LDRSH`. ARM9 reads
the aligned halfword for both instructions.

Hardware references include the
[Arm instruction set tables](https://support.arm.com/documentation/ddi0406/b/Appendices/ARMv4-and-ARMv5-Differences/Instruction-set-support/ARM-instruction-set-support),
[ARM946E-S Technical Reference Manual](https://documentation-service.arm.com/static/5e8e3ee588295d1e18d3aa82)
and [GBATEK ARM CPU reference](https://problemkaputt.de/gbatek.htm).
