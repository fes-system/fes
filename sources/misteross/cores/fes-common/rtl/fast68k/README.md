# FES fast 680x0

A processor that runs what a Motorola 68040 runs, on a pipeline of our own that was
designed for the DE25's FPGA. It is meant to be fast, not cycle-exact: for a real
68020 or 68030 use [m68020](../m68020/README.md). It was written from Motorola's
manuals and contains no RTL or microcode from another core.

**State:** without its FPU it runs Workbench and games on a DE25-Nano, at 170 MHz in
[fes-amiga](https://github.com/fes-system/fes-amiga)'s Amiga 4000. The FPU has run only in simulation.

- All integer instructions of the 68040 in user and supervisor state, its exceptions
  and stack frames, trace and interrupts.
- The 68040's MMU: pages of 4 and 8 KB, three levels of tables, four transparent
  translation registers, PTEST and PFLUSH. An access error has the format 7 frame.
- 16 KB instruction cache, and 16 KB data cache with copyback, both four-way.
- The 68040's FPU: FMOVE, FMOVEM, FADD, FSUB, FMUL, FDIV, FSQRT, FABS, FNEG, FCMP, FTST, FSGLMUL,
  FSGLDIV, their single and double forms, and the conditional instructions. Denormal numbers,
  overflow and underflow need no software. For sines, logarithms, packed decimal and the like it takes the
  68040's exceptions with the state frames that a support package such as Commodore's 68040.library expects.

## How it works

Ten stages: three for fetch, then decode, register read, address, two for the data
cache, execute, and write. One instruction can start in every clock. A branch cache and
a return stack predict where fetch goes. A second, slower path (`fast68k_seq.sv`)
runs what is rare or privileged, step by step through the same pipeline.

An FPU instruction leaves the integer pipeline at write and goes into the FPU's own queue, so
integer code goes on beside it. Additions, multiplications and comparisons start one per clock and take about
a dozen clocks; a division or square root occupies a unit of its own. Results may come out of order; a bit per
register makes an instruction wait for what it needs. While any FPU exception is enabled, one instruction runs at a time.

| File | What is in it |
| --- | --- |
| `fast68k.sv` | The pipeline, hazards, forwarding and retirement |
| `fast68k_front.sv` | Instruction cache, prediction, instruction queue |
| `fast68k_decode.sv` | Common instructions to one, two or three steps |
| `fast68k_seq.sv` | All other instructions, exceptions, control registers |
| `fast68k_alu.sv`, `fast68k_slow.sv` | ALU; multiply, divide and bit fields |
| `fast68k_fpu.sv` | FPU registers, queue, conversions, control registers, state frames |
| `fast68k_fpa.sv` | FPU arithmetic: one pipeline, with a unit for division and square root beside it |
| `fast68k_mem.sv` | Data cache, MMU, accesses past the cache |
| `fast68k_ram.sv` | Block RAM and MLAB wrappers |

## Using it

- **Clock.** One `clk`, no enables. Everything outside at another clock needs a bridge.
- **Lines.** `i_*` reads and `d_*` reads or writes lines of 32 bytes in physical memory. A
  request stays until `*_ack`; the four beats of a read come with `*_valid`. The data
  side wants the beat at `d_addr` first, then the others in wrapping order. An
  instruction line starts at beat 0. A write hands over the whole line at once.
- **Past the caches.** `u_*` carries one byte, word or long word at any address, at the
  right end of the data. `u_req` stays until `u_ack`. With `u_err` a read becomes an
  access error; on a write it is ignored, because the instruction has already finished.
- **Which memory is cached.** `look` shows a physical page. Answer in the same clock with
  `look_nc` high to keep it out of the data cache, whatever the tables say.
- **Write-through.** Without translation, and in pages that are not copyback, every store also
  goes out through `u_*`, one at a time. Fast software needs copyback pages, as on a real 68040.
- **Uncached code.** `i_nc`, high together with `i_ack`, makes an instruction line serve once and not stay.
- **Other masters.** Nothing watches the memory. Software has to push or invalidate the
  caches around DMA, as on a real 68040 without snooping.
- **Interrupts** are autovectored.

## Where it differs from a real 68040

- The clock counts are its own.
- PFLUSH and writes to the MMU's registers always empty the whole translation cache.
- The writeback slots of an access error frame hold only what this pipeline has left
  to do: at most one, in slot 2.
- An enabled FPU exception always comes with the next FPU instruction, before it runs, in a format 0 frame. A real
  68040 reports that of an FMOVE to memory at once, in a format 3 frame.
- FMOVEM loads an unnormal extended number as the normal number of the same value.
- State frames hold what support software reads: the operands, their tags and the command. The rest is 0.

## Tests

`make -C ../../sim/fast68k test` runs all of them; the other targets are listed in that
Makefile. Random instructions are checked against QEMU, dense random programs against the FES
68020, FPU programs against the exact model of [m68882](../../sim/m68882), and exceptions, state frames and the MMU
by directed programs.
