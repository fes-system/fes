# pc386_ddrlat_cpu: the HPS DDR port 0 read-latency probe

Diagnostic only; it never ships. `pc386_ddrlat_cpu.sv` has `fes_i386_cpu`'s
parameters and port list and stands in its place in the DE25 pc386 486SX
machine. It runs no program. It reads guest RAM through port 0 exactly as the
CPU does (`pc386_rom`, the window's guard, the window arbiter, `fes_win_cdc`,
F2SDRAM), bins how long each read takes in machine clocks, and writes the bins
to the ATA disk, so the saved-disk delta carries them off the kit.

## What is measured

Reads are 128-bit beats at pseudo-random addresses (a 32-bit LFSR) in guest
physical 1 MiB..16 MiB: the RAM the runtime zeroes at launch
(`ClearPc386GuestMemory`), above everything `pc386_rom` answers. Every beat is
compared with zero. The next read is issued three clocks or more after the last
was taken. A window is 2^27 clocks (1.114 s at 120.512821 MHz) of one phase;
the phases go round:

| phase | traffic |
|---|---|
| 0 | single beats, one read in flight |
| 1 | 4-beat bursts on 64-byte lines (none crosses 4 KiB), one in flight |
| 2 | the same bursts, two outstanding |

Six histograms a window, each with bins 0..254 clocks and bin 255 for anything
longer, plus the exact count, minimum, maximum and sum:

| # | name | from | to |
|---|---|---|---|
| 0 | first | the edge that takes the command (`read && !waitrequest`) | the edge of its first `readdatavalid` |
| 1-3 | gap2, gap3, gap4 | a burst's previous beat | its next (1 = the following clock) |
| 4 | total | the edge that takes a burst | the edge of its last beat |
| 5 | stall | | edges the command waited under `waitrequest` |

The window's guard has a command register and a skid, so the probe's command
is taken at once (stall is 0 unless the skid is full) and the time the arbiter
makes it wait behind the scanout and presenter ports is inside `first`.

## Record

After a window the probe waits for every beat owed, then writes one record of
16 sectors with WRITE SECTORS (30h, LBA) to LBA 2048 + 16 * (window mod 256):
1 MiB into the disk, eight records to a 64 KiB delta chunk, 2 MiB in all before
the LBAs come round. Use a scratch disk of 4 MiB or more; the probe overwrites
those sectors. Little-endian:

| offset | field |
|---|---|
| 00h | `FESDLAT1` |
| 08h | u16 format (1), u16 record sectors (16), u16 histograms (6), u16 bins (256) |
| 10h | u32 window number |
| 14h | u16 phase, u8 beats a read, u8 reads outstanding |
| 18h | u64 machine clocks since the machine's cold reset at the window's first clock |
| 20h | u32 clocks the window ran (its drain included), u32 nominal window clocks |
| 28h | u32 GOV_N, u32 GOV_D: the machine clock is 100 kHz * GOV_D / GOV_N |
| 30h | u32 commands taken, u32 beats, u32 beats whose data was not zero |
| 3Ch | u32 histogram clash flags (bit n: histogram n saw two events in consecutive clocks; must be 0) |
| 40h | u32 records the drive refused so far, u32 this record's LBA |
| 48h | u32 LFSR at the window's start, u32 lowest guest address, u32 limit |
| 54h | u32 beats that came with no read owed |
| 60h | six of {u32 count, u16 min, u16 max, u64 sum}, histograms 0..5 |
| 200h + 400h * n | histogram n: 256 u32 bins |
| 1FFCh | u32 CRC-32 (zlib) of the 8188 bytes before it |

`scripts/de25_ddrlat_decode.py <disk image | delta chunk files | directory>`
finds every intact record and writes JSON with each figure in clocks and in
nanoseconds. A Stop (Execution hold) drains the window and then resets the
machine, the probe with it: a later release starts again at window 0 and
writes over the first records, so take one launch's records before the next.
On a kit the status ring shows progress: EIP is the window
number, the retired count is the records written, the vector is the count of
records the drive refused.

## Simulation

    python3 boards/de25nano/pc386/ddrlat_sim.py --jobs 4

from `sources/misteross`: `system_tb` on the DE25 window path with the probe
for a CPU, six windows of 2^18 clocks, the launch and Stop the runtime does.
The disk the probe wrote is decoded with the decoder above and every histogram
must equal the bench's own count at the probe's port, bin for bin. The bench
fills the ROM, the guest's first megabyte and the megabyte above 16 MiB with
A5h and plants 128 KiB of it at 9 MiB: every command must lie in 1..16 MiB and
the probe's count of non-zero beats must be the bench's. It also holds the
machine mid-window and mid-record and requires the next record to be written. The bench's
DDR model stands in for `fes_win_cdc` and everything behind it, so the
simulation proves the counting, the record and the guard's three clocks, and
nothing about the real latency.

## Build

Never run by the simulation; needs the Quartus Pro lease and a pushed commit:

    python3 scripts/quartus_jobs.py remote --edition pro --host auto --needs-vendor de25 --commit <sha> -- \
        python3 boards/de25nano/producers/build_pc386_package.py --model 486sx --diagnostic ddrlat \
        --cache-root {cache} --output build/de25-pc386/ddrlat

Without `--diagnostic` the producer stages what it always staged
(`tests/test_de25_pc386_ddrlat.py`). With it, `boards/de25nano/pc386/ddrlat.py`
names the probe in the derived `pc386_system`, adds its source to the captured
set and the Yosys elaboration, and records `diagnostic = ddrlat`, so the
BUILD_ID is the diagnostic's own. The machine clock, PLL, Qsys system, SDC and
every gate are the 486SX's, unrelaxed: the fit must still close timing and
pass the Design Assistant bases, which were reviewed for the CPU. The probe's
registers flatten to `cpu_lat_*`.

## From 120.51 MHz to 61.44 MHz

`first` is a sum of stages clocked by the machine clock, whose time scales with
the clock period, and stages that take a fixed time whatever the machine clock
is. In machine-clock edges:

| stage | machine edges |
|---|---|
| `fes_hps_ddr_guard`: command register | 1 |
| `fes_hps_ddr_guard`: response registers (`returned`, `readdata`) | 2 |
| `pc386_rom`, the window's rebase, `fes_de25_window_arbiter` | 0 (combinational; see below) |
| `fes_win_cdc` command FIFO, write side (`in_wr_ptr_gray`) | 1 |
| `fes_win_cdc` response FIFO, read side: SLAVE_SYNC_DEPTH = 2 synchroniser flops, `empty`, `out_valid` | 4 |
| total | 8 |

The guard's three are checked in simulation (the probe's `first` is the
arbiter port's count plus exactly 3). The bridge's five are read from the
generated `altera_avalon_mm_clock_crossing_bridge` 19.4.1 and its
`altera_avalon_dc_fifo` (MASTER_SYNC_DEPTH = SLAVE_SYNC_DEPTH = 2, no command
or response pipeline), not simulated here.

Fixed in nanoseconds, in the 100 MHz `periph_clk` domain and behind it: the
command FIFO's read side (2 synchroniser flops, `empty`, `out_valid`: 4 edges,
40 ns), the response FIFO's write side (1 edge, 10 ns), the interconnect, the
F2SDRAM bridge and the DDR controller and memory. Each crossing also waits for
the next edge of the receiving clock: 0..10 ns into `periph_clk`, and 0..1
machine period back, which is why consecutive samples spread over two or three
bins.

So with T the machine period (8.298 ns at 120.512821 MHz, 16.276 ns at
61.44 MHz) and F the fixed time,

    first(T) = 8 + F / T clocks,  rounded up to an edge
    F        = (first_120 - 8) * 8.298 ns   (within one machine period)
    first_61 = 8 + F / 16.276 clocks
    time_61  = first_61 * 16.276 ns = F + 130.2 ns   (at 120.51 MHz: F + 66.4 ns)

Convert the histogram bin by bin the same way; the result is good to about one
clock at 61.44 MHz. Two parts do not convert this simply. The arbiter adds no
clock of its own, but a read that arrives while it is serving the scanout or
presenter port waits for that port (the CPU port is served after at most 15
passes over): that wait is the other port's service time, mostly fixed
nanoseconds, and it is the histogram's tail, not its mode. And the burst gaps
do not scale at all: beats enter the response FIFO at no more than one a
`periph_clk` period (10 ns) and leave at one a machine clock. At 120.51 MHz
the machine clock is the faster, so roughly one gap in six is 2 clocks even
from a back-to-back burst; at 61.44 MHz it is the slower and such a burst
arrives with every gap 1. Read gap2..gap4 as nanoseconds between beats at the
source (about 10 ns when the mean gap is near 1.2), not as clocks to convert.
