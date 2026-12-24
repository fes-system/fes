# FES PC/AT 286 development core

PC286 is a standalone 80286 development core, not a 386 speed preset.
There are two independent simulation paths. The first-party `fes_286` RTL is
the timing implementation under development. The pinned MIT-licensed
[SPK286 import](vendor/spk286/README.md) remains a functional speaker control
with provisional timing. The first-party core does not instantiate it.

From the repo root, with Verilator, GNU binutils for x86, mtools and a C++ compiler:

```sh
make -C sources/misteross sim-fes-pc286
```

## Experimental protected-mode entry

Run `make -C sources/misteross sim-fes-pc286-protected` for the protected-mode
guest tests. It sets the native CPU parameter `PROTECTED_ENTRY=1`.
The normal native regression runs the real-mode tests and replays all
1,340 Harris captures on both the default and experimental CPUs. The DE10 package enables protected mode.
The DE25 CPU HDMI persona enables the same protected CPU and AT for Linux and FES OS.

The guest loads an odd-addressed GDT with LGDT, reads it back with SGDT,
sets PE with LMSW and far-jumps to code above 1 MiB. It loads DS, ES and
SS from registers, accesses data through DS and ES and pushes and pops
a word through SS. The test checks the accessed bits, sticky PE, reset,
fetch and operand limits, and READY and HOLD throughout the transition.

Run `make -C sources/misteross sim-fes-pc286-protected-dos` to follow the
directed tests with a FreeDOS boot on the experimental CPU. The target
assembles [PM.COM](sim/pm286.S) and copies it onto a build-local copy of
the pinned floppy. FreeCOM reads the test file and launches PM.COM.
The program computes its GDT base from its DOS load segment, enters
protected mode, checks a selector with VERW and LSL, copies three words
with REP MOVSW and calls a checksum routine. Success halts in selector
0008h with AX=0286h and BX=3100h. The bench resets the guest on the next
run. The test uses the diagnostic BIOS and does not require Windows media.

### Protected instructions and memory

The core accepts readable code and both expand-up and expand-down
data at all four privilege levels. DS and ES can also hold read-only
data or readable code. SS must be writable. LAR, LSL, VERR, VERW and
ARPL accept register and memory operands. The tests check privilege, descriptor types and
destination preservation on failed queries. See the [Intel 286 reference,
selector validation](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=190).

The instruction subset includes ModR/M moves and integer arithmetic,
shifts, multiply and divide, LDS/LES, near calls and returns, conditional
branches, loops, stack frames, PUSHA/POPA and flag transfers. The string
tests include a REP MOVSW that faults on its second word. The handler
reloads ES and returns to the REP prefix. The test counts memory writes
to check that the first word was copied only once. Unsupported instructions
still stop explicitly. Reserved two-byte opcodes such as 0F FF deliver
#UD through the IDT. The tests cover restarting through the handler,
decimal adjustment and expand-down data and stack boundaries.
A ring 3 test calls a ring 2 conforming segment through the LDT,
checks that CS retains ring 3 and returns on the original stack.

LMSW leaves the real-mode segment caches usable until each segment is
reloaded. A guest can finish a procedure on its original stack after
setting PE. IN, OUT, INS and OUTS require CPL <= IOPL. A privilege
violation raises #GP(0) before any operand or port access. Each REP
iteration checks the entire memory operand, including the destination
of INS before reading the port.

### Interrupts and exceptions

The same test loads and stores the IDTR in both modes. In real mode,
LIDT relocates the four-byte vector table. In protected mode, INT n, INT3,
INTO, external INTR and CPU exceptions use 16-bit interrupt and trap gates.
Same-level handlers use the current stack. IRET validates the return
frame before restoring CS:IP, FLAGS and the stack. The
[Intel 80286 reference, chapter 9](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=172)
describes the frame and error codes.

The guest tests cover divide retry (#DE), single-step (#DB), invalid MOV
to CS (#UD), unavailable coprocessor (#NM), descriptor presence (#NP),
stack bounds (#SS), general protection (#GP) and double fault (#DF).
They check nested handlers, the external error-code bit, interrupt wake
from HLT, and an IRET fault with the original frame intact. A handler
can pop the error code, adjust the saved IP and resume the program.

### Local descriptors and privilege changes

LLDT and LTR load the hidden table bases and limits from GDT system
descriptors. LTR marks the available 286 TSS busy. SLDT and STR expose
the selectors. These instructions support register and memory operands.
A null LDTR disables local lookup. With a loaded LDT, selector 0007h
names its first slot at RPL 3.

The guest returns from ring 0 to a local code segment with IRET, pushes
a marker, calls an interrupt gate and recovers the marker on return.
The CPU reads SS:SP for the target ring from the current TSS, checks
the incoming stack and saves the previous SS and SP ahead of FLAGS,
CS and IP. Tests exercise each TSS stack pair, invalid TSS (#TS),
stack faults, gate DPL checks, denied privileged operations and the
invalidation of inaccessible data segments on outer returns.
See the [Intel iAPX 286 reference, task state](https://bitsavers.computerhistory.org/components/intel/80286/210498-003_iAPX_286_Programmers_Reference_1985.pdf#page=143).

### Call gates and hardware tasks

The protected guest tests exercise immediate and memory-indirect far
transfers. A ring 3 caller pushes two arguments and calls a ring 0
procedure through an LDT call gate. The callee reads the copied words
through SS and executes `RETF 4`. The test checks argument order and
the restored caller SP. A sweep covers all 32 counts and both alignments
of each stack. The tests also check a same-ring GDT gate, a direct
far call, denied gate access and truncated arguments and pointers.

Far CALL and JMP can select a 286 TSS or a task gate. IDT task gates
also handle interrupts and faults. The guest tests switch between
three tasks and follow both backlinks with nested IRET. They check
saved registers, busy bits, the NT flag, the incoming LDT, MSW.TS and
CLTS under READY waits and HOLD. Negative cases include a busy target,
a short TSS, an invalid backlink, an invalid incoming data selector
and task-gate recovery when the new SS cannot be loaded.
See the [Intel 286 OS Writer’s Guide, switching tasks](https://www.bitsavers.org/components/intel/80286/1983_iAPX_286_Operating_System_Writers_Guide.pdf#page=85).

### Shutdown and real-mode return

Run `make -C sources/misteross sim-fes-pc286-shutdown` for the
[AT reset test](sim/native_shutdown_tb.sv). The protected-mode suite
also runs it. The [guest](sim/shutdown286.S) forces two shutdowns
using a zero-limit IDT and INT 3. Each time, the CPU resets, fetches
the BIOS at FFFFF0h and resumes the guest in real mode. The test
checks the return frame, general and segment registers, PE, and the
CMOS shutdown byte. It needs no private disks.

The native AT wrapper enables this reset path with `PROTECTED_ENTRY=1`.
The test assembles the AT firmware with `PC286_PROTECTED_RETURN=1`
for the [AT CMOS 09h block-move return](https://bitsavers.trailing-edge.com/pdf/ibm/pc/ps2/bios/System_BIOS_for_IBM_PC_XT_AT_Computers_and_Compatibles_198908.pdf#page=140).
Other CMOS values follow cold startup. The DE10 pipeline samples shutdown on the guest edge
and commits a CPU-only reset through the scheduled transition.

A private functional simulation booted MS-DOS 6.22 and ran Windows
3.11 OEM with `WIN /S`. Enter in Program Manager opened File Manager
and displayed the Windows directory. This used the opt-in CPU and VGA
RTL with host models for memory, disk, interrupts, timers and keyboard.

The same CPU booted an installed OS/2 1.30 Extended Edition UK FAT
disk prepared in QEMU. The private AT fixture also provided BIOS drive
tables, floppy detection, RTC interrupts and interrupt-driven ATA.
The first disk boot ran the Extended Edition setup script. After the
custom diskette prompt the simulator saved a disk snapshot. A cold boot
of that snapshot reached Desktop Manager. Enter opened File Manager,
and Down changed the selected directory from `C:\` to `C:\OS2`. This
exercise covers the base OS and does not qualify optional EE services.

For a command-line check a disk copy used `PROTSHELL=C:\OS2\CMD.EXE`,
`PROTECTONLY=YES`, no swapping and no DOS or PM drivers. `VER` reported
1.30 and `DIR OS2\CMD.EXE` listed the file and returned to the prompt.

These functional probes are separate from the full-system regressions below.
Protected mode timing remains unqualified against physical 286 silicon.

### Protected AT system simulation

Run `make -C sources/misteross sim-fes-pc286-protected-system` for the
FreeDOS system regression. It builds a separate ROM with the CMOS 09h
return path, drive 80h parameter table and IRQ6 service. ATVGA checks
the BIOS and CMOS drive descriptions and resets the empty floppy
controller through the ISA ports. It checks the interrupt flag in the
BIOS data area and reads the controller's sense result. The ordinary
system assertions still check VGA output, audio, keyboard, disk writes,
save acknowledgement and DDR hold. This exercises the protected-capable
machine in real mode. The CPU tests above exercise protected instructions.

#### Automated Windows and OS/2 regression

From the repository root, point the runner at the two private installed
fixtures used for the desktop results below. Use absolute paths.

```sh
export PC286_WINDOWS_DISK=/private/win.img
export PC286_OS2_DISK=/private/os2-reboot.img
python3 sources/misteross/scripts/pc286_guests.py
```

With those variables set, `make test-changed TEST_CHANGED_ARGS="--base origin/main"`
also runs the pair when PC286 is affected. Unset both to leave the long
guest run out of ordinary development tests. Setting only one is an error.
Public tests exercise the driver with synthetic frames. No guest media
is downloaded or included.

The [runner](../../scripts/pc286_guests.py) checks both sizes and SHA-256
digests before building the protected system. The fixtures are the original
MS-DOS 6.22 / Windows 3.11 OEM disk with automatic `WIN /S` and the OS/2
1.30 EE UK FAT disk after first-boot setup. A different installation,
including a disk modified by a save test, needs independent validation
of the expected desktop layout before changing these checks.

The two cold boots run in parallel. Each has a 550 million CPU tick limit
and an eight-hour wall limit (override in seconds with `--timeout`).
The runner matches SHA-256 digests of RGB rectangles in 640×480 VGA
captures. It waits for the correct desktop with File Manager selected,
sends Enter through the GP keyboard mailbox, and checks the Windows
directory or the OS/2 directory tree. On OS/2 it also sends Down and
checks the new selection. A pass requires the last view in the final
capture, a clean bench exit including protected execution and a drained
key queue, and an unchanged disk digest. A missing checkpoint fails even
when the bench exits successfully.

The printed private run directory contains one JSON result, log, key
inbox and frame directory per guest. Keep these out of Git. The bench
discards writes in simulated DDR. These tests cover boot and interaction,
and the physical save and cold relaunch checks remain separate.

#### Interactive diagnostic

For a private boot, use an installed raw ATA disk of exactly 260 cylinders,
16 heads and 63 sectors per track (134,184,960 bytes). The diagnostic BIOS
table and mailbox use that geometry. From the repository root, set
`DISK` to an absolute image path and `RUN` to a new private run directory.
Use a fresh inbox for each run.

```sh
make -C sources/misteross pc286-protected-system-build
cd sources/misteross/build/sim/fes-pc286-native/protected-system
PC286_AT_INBOX="$INBOX" obj/Vpc286_system_tb "$DISK" "$RUN" 550000000
```

Set `INBOX` to the absolute path of an existing empty file before launch.
To send Enter append `28` and a newline, for Down append `51` and a
newline. Append `stop` on its own line to finish early. The program
sends make and break events through the GP mailbox, spaced 18 ms apart
in simulated time. OS/2 temporarily disables the keyboard when handling
scan codes and dropped input at 2 ms spacing. Disk writes stay in
simulated DDR. Do not set `PC286_AT_SAVE` for this test.

The last argument limits CPU ticks. The bench writes PPM snapshots of
the RTL VGA capture buffer every ten million ticks and at exit. Check
the images before and after input. A successful process exit only checks
frame delivery, some protected execution and keyboard queue drain.
Production ROMs, package settings and hardware qualification are separate.

#### Private full-system results

The same installed disks described above booted through `pc286_system`,
including its RTL AT devices, GP input mailbox and VGA capture path.
The bench models external memory. These were cold boots of existing
disks. Neither installation nor save and relaunch was tested here.

| Guest | Captured before input | Captured after input |
| --- | --- | --- |
| Windows 3.11 OEM, `WIN /S` | Program Manager with File Manager selected at 300 million CPU ticks | Enter opened `C:\WINDOWS` with 41 files at 360 million ticks |
| OS/2 1.30 EE | Desktop Manager with File Manager selected in Main at 340 million ticks | Enter opened the directory tree at 410 million ticks. Down selected `C:\OS2` at 420 million ticks |

Both desktop runs used the diagnostic bench with ISA tracing and
individual key requests at the original 2 ms make/break spacing. The
final inbox runner used the same ROM and repeated the OS/2 command-line
boot at 18 ms spacing. `VER` printed 1.30 and returned to the prompt.
Some text glyphs were distorted in the command-line capture.

## First-party timing slice

`sim-fes-pc286-native` advances the RTL by one guest clock per tick.
It checks each Ti/Ts/Tc against 936 cold-start
[SingleStepTests/80286 hardware captures](https://github.com/SingleStepTests/80286/tree/9f14df00aa67b14ac8f4d3b8e078fa558729ea06)
from a Harris N80C286-12. The [capture setup](https://github.com/SingleStepTests/80286#why-not-an-intel-286)
steps a physical chip at low speed. The part number gives its speed
grade. The suite covers the first 16 unprefixed NOPs, 18 `LOOP`
cases (eight even and eight odd taken targets and both fall-through cases),
20 `JNE` and 28 `JE` cases, 256 register `INC CX` and `DEC CX` cases, 32
register-immediate moves, 223 direct word `INC` and `DEC` cases, 109 direct
word `CMP` immediate cases, 16 short jumps, 122 accumulator-immediate
operations and all unprefixed immediate byte `IN` and
`OUT` cases for `42h`, `43h` and `61h` at that corpus revision. All 82,063 selected
captures start on eight-byte boundaries. Odd instruction addresses are
covered separately by directed tests.

The replay checks latched address and active byte lanes at Ts, active write data at Tc,
and final IP, AL, CX and arithmetic status flags. It seeds the initial flags
and drives the recorded read responses into the RTL.
It does not read speculative Tc/Ti address pins as current transfer addresses.
The memory cases preserve the timing and data of aligned and split word
transfers. The captured data addresses are expressed as offsets within
DS, which is zero in the replay. One aligned `DEC` case (3094) starts its
read one clock earlier than the other aligned word cases and remains open.
The odd `CMP` replay covers cases that record both expected operand bytes.

For port `61h` specifically, the RTL matches all 21 immediate byte
reads and 24 immediate byte writes. Counting from the first instruction
fetch at T0, the upper byte lane is active at Ts on T9 and the transfer
completes at Tc on T10. The HALT notification occurs at T14 after IN
and T12 after OUT. The captures exercise one instruction at a time.
The wider replay adds 22 word reads and 24 word writes at 61h, all
matching. These 91 records cannot measure the delay between consecutive
instructions on an AT.

The DX forms reach Ts at T8 after refill, one clock ahead of immediate
ports. Once queued, both encodings use the same execution timings in
Intel's tables for [IN](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=253)
and [OUT](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=289).
A split word OUT releases the execution unit on the second Ts. The bus
unit holds the last byte through READY waits. A word at FFFFh carries
into A16 on the second transfer. The AT decodes the low 16 bits.

The default test runs [16 more records](sim/reference/harris-ports.tsv)
for E5, E7 and EC through EF, including even, odd and FFFFh starting
ports. Regenerate them with `extract.py --port-sample` using the pinned
captures. All eight general registers are checked for these tests.

Intel lists two execution clocks for register
[INC](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=254),
[DEC](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=246)
and [MOV immediate](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=281).
The Harris traces distinguish the cost of the encoding on refill. The
table uses the same T0 and HALT events as the port tests.

| First instruction | Body bytes | HALT | Matches in the wider replay |
| --- | ---: | ---: | ---: |
| `41`, `49` (INC or DEC CX) | 1 | T10 | 2,000 / 2,000 |
| `FF C1`, `FF C9` (INC or DEC CX) | 2 | T11 | 224 / 224 |
| `B0` (MOV AL,imm8) | 2 | T11 | 5,000 / 5,000 |
| `B9` (MOV CX,imm16) | 3 | T12 | 4,976 / 5,000 |

The CPU charges an extra clock per body byte after the first on refill
for these instructions. Previously the one-byte INC and DEC reached HALT
at T11 and both immediate moves at T10. A mixed register sequence checks
the two-clock spacing after startup, byte forms and carry preservation.
A separate jump checks IP after a segment override on NOP.

All eight AL immediate operations in this group have their halt notification
at T12 in the pinned cold-start traces. The old core reached T9. The
[Intel instruction timings](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=288)
give three execution clocks. The model adds one clock for the first
instruction after refill. Extending this cold-start cost to branch targets
is provisional. The short jump target starts at T10, as for a taken Jcc.
A running test checks the port B mask and the read-to-write interval
at both code parities with zero-wait memory. With immediate I/O responses
the first IN/OR/OUT takes 10 clocks from read completion to write
completion. The following IN/AND/OUT takes 9. Each extra I/O wait adds
one clock to that interval. The test covers 0, 1, 4 and 8 waits.

`sim-fes-pc286-native` also runs the native CPU's fabric-clock test. A 100 MHz
fabric supplies a 12 MHz guest enable, and the CPU keeps its state between
guest edges. The adapter holds an early device response until the next Tc
sampling edge and extends Tc when READY is late. It holds an early interrupt
vector until the CPU completes the second Tc of the vector acknowledge.
The test exercises early and coincident responses, split RAM words, port B,
multiplication and shifts.

### AT bus and refresh

The native target runs `sim-fes-pc286-at-bus` on a 100 MHz fabric. The
timing model uses one normal-mode configuration from the
[C&T CS8221 NEAT data book](https://bitsavers.trailing-edge.com/components/chipsAndTech/CS8221_NEAT_Data_Book_198710.pdf#page=25).
The 24 MHz reference gives a 12 MHz CPU and BCLK, with SYSCLK at
6 MHz. These are clock enables. The model implements the following
wait fields at index and data ports `22h` and `23h`.

| Register | Reset fields | Firmware | Meaning |
| --- | --- | --- | --- |
| [82C211 RA2, 62h](https://bitsavers.trailing-edge.com/components/chipsAndTech/CS8221_NEAT_Data_Book_198710.pdf#page=31) | 3Ch | 18h | Four byte waits and one word wait in SYSCLK units after POST |
| [82C212 RB7, 6Bh](https://bitsavers.trailing-edge.com/components/chipsAndTech/CS8221_NEAT_Data_Book_198710.pdf#page=50) | 23h | 23h | One DRAM wait and three unshadowed ROM waits in CPU clocks |

Firmware leaves RB7 at its reset waits. The bus fixture also selects
zero DRAM waits and restores one. Only the listed fields read back.
The clock source, normal mode, command delay and memory map are fixed.
The VGA aperture uses the VGA device's own READY. A slow backing store
can extend any local memory access.

Each I/O transfer aligns to SYSCLK. AT-Ts, AT-Tc and each wait take
two BCLKs apiece. A one-BCLK command delay moves the leading edge.
After POST a direct byte access takes 12 or 13 Tc samples, including
11 or 12 with READY low. A word at the ATA data register takes 6 or 7.
Other word accesses use two byte commands. Each INTA uses one byte
slot and suppresses ordinary I/O strobes. The bench checks the
command edges, both acknowledges and the vector, then executes IRET.
In the timer handler the `IN/OR/OUT` port B accesses are 22 CPU clocks
apart. The test allows either fabric phase, 183 or 184 clocks, and
measured 183 (1.83 µs). The earlier AT model measured 142.

PIT channel 1 runs in mode 2 with divisor 18. Its rising edge requests
refresh. The CPU samples HOLD on BCLK. The earliest grant is two
clocks after the first high sample. The final Tc passes through Ti
before the grant. After the first low sample HLDA falls one clock later,
with another clock before the next Ts. See
[Intel 210760-002, figures 3-63 to 3-65](https://www.dosdays.co.uk/media/intel/210760-002_80286_Hardware_Reference_Manual_1987.pdf#page=112)
and [Harris figure 29 and bus priorities](https://www.dosdays.co.uk/media/harris/80c286.pdf#page=33).
The controller holds REF for four
SYSCLKs following the [82C211 waveform](https://bitsavers.trailing-edge.com/components/chipsAndTech/CS8221_NEAT_Data_Book_198710.pdf#page=37).
Port B bit 4 toggles on granted refresh. The tests check duration,
bus exclusion, the toggle, pending HOLD across the INTA pair and 73
request positions covering split memory, odd I/O and an implicitly
[locked memory exchange](https://datasheets.chipdb.org/Intel/x86/286/datashts/210253-016.pdf#page=3).

The guest also exercises both A20 controls and PIT2. It reads and
executes a test sector at LBA 201,268. The bench checks all 512 bytes
in RAM, the 64 disk beats and 256 ATA word reads. These tests establish
the implemented timings. The board profile still needs a continuous
trace from a matching machine.

### Refresh phase and calibration

The [phase test](sim/native_refresh.svh) drives PIT1 edges into a second
copy of the refresh controller. It uses the same CPU, RAM, bus, I/O
timing and [LUTE286 instructions](sim/refresh.S) as the DOS probe.
It skips DOS and interrupts. The normal AT tests use the board's PIT.
The default regression sweeps calibration and a short section of key 6.
To repeat the longer runs from `sources/misteross`, use these commands.

```sh
make sim-fes-pc286-refresh PC286_REFRESH_ARGS='+details +waits=0'
make sim-fes-pc286-refresh PC286_REFRESH_ARGS='+details +waits=1'
make sim-fes-pc286-refresh PC286_REFRESH_ARGS='+periodic'
for step in 2620 1558
do
    for delay in 17 18
    do
        make sim-fes-pc286-refresh PC286_REFRESH_ARGS="+details +step=$step +delay=$delay"
        make sim-fes-pc286-refresh PC286_REFRESH_ARGS="+periodic +last=0 +step=$step +delay=$delay"
    done
    make sim-fes-pc286-refresh PC286_REFRESH_ARGS="+details +step=$step +delay=21 +waits=0"
done
```

In the single-request sweep, the harness injects one request at
each BCLK across two passes and measures elapsed time across three.
The note windows straddle the first gate rise. Offset −1 is the
no-refresh control. The last two columns count positions where the
CPU dispatched or decoded at least one instruction while HLDA was high.

| Workload at `a74307b48` | Positions | Extra clocks | Dispatch | Decode |
| --- | ---: | ---: | ---: | ---: |
| Calibration, zero waits | 58 | 8–14 | 10 | 0 |
| Calibration, one wait | 70 | 9–14 | 14 | 0 |
| Key 6 or 1, one wait, N=17 | 1,072 each | 6–14 | 84 | 20 |
| Key 6 or 1, one wait, N=18 | 1,116 each | 6–14 | 84 | 20 |
| Key 6 or 1, zero waits, N=21 | 1,024 each | 8–14 | 68 | 16 |

The note rows report counts per key. All 6,552 placements had 11
or 12 clocks of HLDA, including eight clocks of REF.
The bus remained quiet during the grant. Execution from queued bytes
can overlap refresh, so adding a fixed stall per request would miss
the observed spread. Port B reads preceded their writes by 20–36
guest clocks across these windows.

The periodic test keeps the fractional PIT phase across grants.
It counts increments after the first write for 659,105 guest clocks,
one rounded BIOS tick. The no-refresh control reached 18,831.
With one RAM wait and ongoing refresh, `1c11cc2af` reached 17,944
at all 182 starting offsets. The sampled grant model reached 17,614
at 133 offsets and 17,615 at the remaining 49. Both versions select
17 delay iterations. Disabling refresh would
select 18. The [full game](#native-at-results) also pays for interrupts.

Use `+first=` and `+last=` to restrict the starting offsets. For
periodic notes the harness checks 2,000 port writes and reports the
clocks from the first to the last. Divide by 1,999 for the mean
interval. The separate disable pair is outside this window.

At offset zero with one RAM wait, key 6 averaged 567.57 clocks at
17 iterations and 591.57 at 18. Key 1 averaged 567.61 and 591.66
clocks. The extra iteration increases the interval by about 2 µs
on both paths. These are isolated loop measurements. The DOS and
game runs below include the PIT speaker and interrupts.

### Queued and cold instruction timing

The original synthetic tests exercise two added READY waits per selected
transaction, consecutive no-wait transfers, the high reset alias, an odd fetch
at the CS limit, a running four-iteration port-write loop, and an unsupported
opcode stop. The running loop covers state and I/O counts, not calibrated timing.

The warm RAM-loop probe prints guest clocks for the calibration and delay
shapes from the [lute pitch study](../../../../docs/validation/2026-11-15-pc386-u6-lute-pitch-cause/summary.md).
It measures taken iterations from bus writes after startup, with zero, one
or four waits on both fetches and operands. It isolates code alignment by
running each loop at both parities, and checks instruction order with a
third loop that compares before decrementing the counter. These are native
RTL observations. Game pitch and physical-board timing need their own captures.

Intel gives seven clocks plus one per target byte for a taken
[conditional branch](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=262)
and [short JMP](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=264).
The cold Harris cases place the first target fetch at T10. For an already
queued short branch the model allows the redirect two clocks sooner.
A running test checks successive target fetches for JNE and JMP with
NOP, OR AL, both INC CX encodings and both MOV widths. The aligned
four-byte memory DEC plus taken JNE takes 7 + 7 + 4 = 18 clocks with
zero waits. A delayed write still holds the bus until READY.

The [Intel 286 datasheet](https://datasheets.chipdb.org/Intel/x86/286/datashts/intel-80286.pdf#page=31)
limits real-mode lookahead after a control transfer to six bytes. The old
model decoded the following instructions before resolving the branch and
could fetch 15 bytes past it. The IU now holds the suffix in the byte
queue. The tests check the bus bound on every taken iteration and require
the same time with HLT or the timed probe's continuation after the loop.

| READY waits per memory cycle | Calibration even/odd | Delay even/odd | Compare-first even/odd |
| --- | --- | --- | --- |
| 0 | 29 / 29 | 18 / 19 | 29 / 29 |
| 1 | 35 / 35 | 22 / 23 | 36 / 36 |
| 4 | 58 / 58 | 38 / 38 | 62 / 62 |

These are guest clocks per warm taken iteration. With zero waits the
12 MHz 86Box interpreter gave 29 / 29, 18 / 18 and 27 / 27 respectively.
With three-clock RAM the interpreter gave 36 / 36, 23 / 23 and
36 / 36. It does not show the same alignment sensitivity. With one
wait, the native even delay and calibration are each one clock faster.
The previous RTL took 31 clocks for calibration and 20 / 21 for the
delay without waits.
The cold fall-through branch captures put the following HLT
notification at T13. The warm path uses the 286 manual's three-clock
fall-through time. Warm instruction overlap and motherboard timing still
need hardware captures.

To regenerate [the compact oracle](sim/reference/harris-12mhz.tsv), use
[extract.py](sim/reference/extract.py) with the pinned revision's
`v1_real_mode` captures and `revocation_list.txt` in one directory. The
script lists required names and SHA-256 digests in `SOURCES` and retains
the case numbers and hashes. The offline table covers all 13 `OR AL,03h`
and 13 `AND AL,FCh` samples and the first 16 cases for each remaining AL
operation. The one-byte CX and immediate MOV forms contribute the
first 16 cases each. For the full set of 40,000 accumulator ALU cases
and the other 814 captures, run these commands from `sources/misteross`.

```sh
python3 cores/fes-pc286/sim/reference/extract.py --all-al "$CAPTURES" >build/harris-all-al.tsv
make sim-fes-pc286-native PC286_REFERENCE=build/harris-all-al.tsv
```

### Register and memory MOV timing

The native target also runs [120 MOV traces](sim/reference/harris-mov.tsv)
from the same revision and license. These cover 88h to 8Bh, register
and memory operands, byte lanes, aligned and split words, all four
ModR/M addressing modes and segment overrides. The first available
case of each opcode, prefix presence, addressing class and lane
sequence is selected in file order. The test restores all eight
general registers, CS, DS, ES, SS, IP and flags. It uses physical
operand addresses and checks all eight general registers on exit.

Intel gives [two clocks between registers, three for a store and
five for a load](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=281)
and [another clock for base plus index plus displacement](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=214).
On refill the captures put the first unprefixed operand Ts at T9
without displacement, T11 with displacement and T12 for the three-term
form. A segment override shifts the operand by one clock. Its cost
overlaps the decode of a five-byte instruction. The bus can retain
the last store beat after execution advances. The directed tests
sweep HOLD across back-to-back stores and readback at both instruction
alignments with zero, one and three READY waits (523 runs).

To regenerate the sample and run the complete MOV comparison, place
`88.MOO.gz`, `89.MOO.gz`, `8A.MOO.gz`, `8B.MOO.gz` and the revocation list
in `$CAPTURES`. Run from `sources/misteross` after the native target.

```sh
r=cores/fes-pc286/sim/reference
python3 "$r/extract.py" --mov-sample "$CAPTURES" >build/harris-mov.tsv
cmp "$r/harris-mov.tsv" build/harris-mov.tsv
python3 "$r/extract.py" --mov-rm "$CAPTURES" >build/harris-all-mov.tsv
build/sim/fes-pc286-native/obj/Vfes_286 --mov-rm build/harris-all-mov.tsv
```

The full MOV run matches 17,481 of 17,510 non-exception captures with
no prefix or one segment override. It exits with failure for 29
one-clock differences. The unprefixed memory subset went from zero
exact phase matches to 11,986 of 12,012. These results are separate
from the older sweep below.

### Instructions exercised by DOS

The [234 offline cases](sim/reference/harris-dos.tsv) cover stack
transfers, FLAGS, decimal conversion, byte lookup, multiplication, division,
string I/O and coprocessor probes. The bench checks the complete FLAGS word for this group.

#### Byte lookup and decimal conversion

The TOPBENCH opcode test uses DAA, DAS, AAA and AAS. DAA and DAS
adjust packed digits in AL. DAS also sets carry when subtracting six
borrows from AL even if the high digit needs no correction. AAA and AAS
add or subtract 0106h from AX when adjusting and always clear the high
nibble of AL. The [Intel manual](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=244)
documents three clocks per instruction and leaves some flags undefined.
On the Harris part, the status bits reflect the byte result before
masking that nibble. A queued test checks 12,288 combinations of AL,
AH, AF and CF. All 20,000 unprefixed hardware records match, including
the full FLAGS word and HALT at T11.

DOS uses `CS:XLAT` while starting up. XLAT reads one byte at the
16-bit sum of BX and unsigned AL, using DS unless a segment prefix
selects another table. The Harris captures issue the read at T8 and
HALT at T13. A single segment override moves both one clock later.
The offline sample checks both byte
lanes for every segment and for the unprefixed form. The queued test
varies HOLD and READY across a store, an offset wrap, a CS override
and a read at DS:FFFF.

The date prompt in DOS 3.x uses AAM to split a number into digits.
AAM and AAD share the existing byte divider and multiplier and use
the radix encoded in the second byte. The unprefixed captures reach
HALT at T25 and T23, respectively. On the Harris part, AAM clears
OF, AF and CF. AAD sets AF from the low-nibble addition and sets
both OF and CF from the byte carry. Intel leaves these three flags
undefined. The offline sample
includes decimal and other bases. A separate queued test round-trips
all 256 inputs in 16 + 14 clocks, using the execution times in the
[80286 reference manual, pp. B-16 and B-17](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=224).
AAM with radix zero takes the divide-error path. The directed tests
check the faulting IP, preserved operands, IRET and exception entry.
In all 11 pinned D4 captures, the first stack write starts at T25,
one clock after an unprefixed byte DIV with a register operand.

#### Stack transfers and FLAGS

The PUSHA and POPA sample covers aligned, odd
and wrapping frames. PUSHA writes DI through AX at increasing offsets
from SP−16. POPA reads AX at SP+14 first, then DI through CX from SP,
including a read of the saved SP slot whose value it discards.
The offset wraps between words. In particular PUSHA with SP=0 writes
SS:FFF0 through SS:FFFF. The core stops before any operand if a word
would cross the segment limit. The exception and shutdown paths for
these odd starting offsets are still unimplemented.

The next word may start on the preceding word's last READY clock.
HOLD may separate words but cannot interrupt a split word. The
queued round-trip test varies HOLD across 776 combinations of
alignment, wrap and READY waits. PUSHF and POPF use the same
implicit stack address calculation. Real-mode POPF and IRET leave
the top four flag bits clear. A DOS memory manager can test those
bits to distinguish the 286 from a 386. The directed test sets and
clears the writable bits and checks both paths with PUSHF.

#### Procedure stack frames

CheckIt 2.1 reads the machine status word and executes `ENTER 0,0`
during its hardware scan. ENTER pushes BP and uses the low five bits
of the nesting level. A nonzero level copies the caller's pointers
in order from SS, then pushes the new frame pointer. The CPU can
start each stack write on the preceding read's last READY clock,
including when their word alignments differ. LEAVE restores both
SP and BP. A word crossing SS:FFFF still stops the core before any
operand transfer. Stack fault delivery remains open.

The [Intel reference manual](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=248)
gives 11, 15 and 12 + 4n clocks for queued ENTER at levels 0, 1
and n ≥ 2. The directed tests check these counts and five clocks for
LEAVE on aligned RAM without waits. They also check 1,184 combinations
of alignment, stack wrap, overlapping frames, READY and HOLD. The
unprefixed hardware replay matches 3,939 of 3,959 ENTER records and
all 3,769 LEAVE records. The remaining 20 each have one extra idle
clock in the RTL.

#### Integer multiplication and division

A DOS CPU speed check opens the port 61h gate around 1,000 repetitions
of `MUL DI` plus loop control. The original implementation took 19 clocks
per queued multiply. The test now isolates the same operation and checks
21,000 clocks from the first multiply to the following HALT, after
subtracting the NOP and HALT overhead.

| Operation | Byte register | Word register | Byte memory | Word memory |
| --- | ---: | ---: | ---: | ---: |
| [MUL](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=284) | 13 | 21 | 16 | 24 |
| [IMUL](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=252) | 13 | 21 | 16 | 24 |
| [DIV](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=247) | 14 | 22 | 17 | 25 |
| [IDIV](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=251) | 17 | 25 | 20 | 28 |

The directed tests check 78 queued cases, including both immediate
encodings of IMUL and eight register operands with a segment override.
These times assume aligned operands and no wait states. A segment override
costs one clock, including on an F6/F7 register operand. Base plus index
plus displacement adds one clock. On refill, the immediate and displacement
can move the next prefetch by a clock.

The Harris part sets AF and derives SF, ZF and PF from the high product
or remainder. DIV and IDIV also leave CF and OF equal. These flags
are undefined in the Intel manual. The replay still compares all of them.
Of 30,387 unprefixed captures that complete without an exception, 30,320
match exactly. In 67 the RTL inserts one extra idle clock.

The Harris byte IDIV cases 952, 1085 and 4297 record a quotient of −128
for mathematical quotients below −128. The byte divider uses an
eight-bit partial remainder in this overflow path and commits the
corrected remainder when the resulting quotient is −128. The directed
tests cover the three results and two nearby values that raise divide
error. The finite-width rule agrees with the
[SPK286 reference](https://github.com/aitorgomez-net/SPK286/blob/f1e40898645e256c220468b4a813c0b1fd302d74/tools/muldiv_reference.py).

#### Divide-error entry

DIV and IDIV delay the exception to the captured entry cycle, then chain
the three stack writes and two vector reads. AX and DX retain their
input values. The saved frame contains the faulting IP and the status
flags the Harris part exposes on the failing divide. In unsigned
high-part overflow, those flags come from the penultimate subtraction.

The directed bench checks the bus slots and saved frame for eight
faults, including AAM with radix zero, DIV and IDIV with byte and word
operands, an odd RAM operand and a register operand with an ES override.
Strict replay matches 10,046 of 10,065 divide errors, including all 11
AAM cases and the four pinned F6/F7 divide groups.
The other 19 differ by one extra idle clock. The captured address and
status pins identify the first difference in all 18 unprefixed cases.
Replay still reports each differing row as a failure.

```sh
python3 cores/fes-pc286/sim/reference/extract.py --divide-faults "$CAPTURES" >build/harris-divide-faults.tsv
build/sim/fes-pc286-native/obj/Vfes_286 --divide-faults build/harris-divide-faults.tsv
```

#### String I/O

Civilization uses `REP OUTSB` to program the VGA palette at 3C9h.
INS transfers from DX to ES:DI. OUTS uses DS:SI or its segment
override and writes to DX. Only the memory index steps with DF.
A word at port FFFFh carries into address bit 16. A word at memory
offset FFFFh stops before touching the port, even on a later iteration.
An interrupt between elements stacks the address of the first prefix.

With queued instructions, aligned words and no waits, the tests check
five clocks for a single transfer and
[5 + 4 × CX for REP](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=300).
The directed bench checks 12,544 combinations of direction, alignment,
count, segment, READY and HOLD. It also interrupts INSW and OUTSW on
the second element and resumes with IRET. The cold replay matches
6,423 of 6,426 records with no prefix or a single F2h or F3h prefix.
All three differences include an extra idle clock in the RTL.

#### Empty 287 socket

The AT has no 80287. The CPU still issues the
[processor extension commands](https://www.dosdays.co.uk/media/intel/210760-002_80286_Hardware_Reference_Manual_1987.pdf#page=214)
for D8h through DFh. It sends the opcode and ModR/M to port F8h,
then the instruction pointer and, for memory forms, the operand
pointer to FCh. With PEREQ inactive no transfer to or from the
operand takes place. This lets a DOS program test for a 287 with
FNINIT and FNSTCW. A directed test also checks FNSTSW with a segment
override, WAIT, READY stalls and HOLD. The SingleStepTests captures
cover WAIT and D8h only. Warm ESC timing and the other escape
opcodes still need hardware traces.

The complete DOS opcode table uses the pinned `.MOO.gz` files for
`27 2F 37 3F 60 61 69 6B 6C 6D 6E 6F 9B 9C 9D C8 C9 D4 D5 D7 D8`,
groups 4 through 7 of F6 and F7, and the revocation list. It accepts one segment override on XLAT and
a single F2h or F3h prefix on INS and OUTS. The other cases are
unprefixed. Strict replay matches 106,806 of 106,907. The 101
differences have an extra idle clock, and one also has a different HALT
address.

### Wider cold-start timing check

Use the same pinned inputs for an expanded check of the supported forms.
This includes all immediate byte ports, all branch targets in the selected
files, and the direct word DEC outlier. It reports each mismatch and exits
with an error if any differ. It does not change the default regression set.

```sh
python3 cores/fes-pc286/sim/reference/extract.py --sweep "$CAPTURES" >build/harris-sweep.tsv
make sim-fes-pc286-native PC286_REFERENCE=build/harris-sweep.tsv
```

The wider replay matched 81,847 of 82,063 captures. Before the register
refill change all 12,000 additional cases failed. Of the 216 remaining
differences, 24 MOV CX,imm16 captures show HALT at T11. The other 192
are unchanged from the 70,063-case replay. They comprise 116 IN (all at
port 00h), 60 OUT, six LOOP, five conditional jumps, four short jumps and
one DEC. All 216 differ by one extra Ti in the RTL. Advancing
one clock at the first discrepancy matches every remaining checked
bus cycle and final register and flag check. Each still fails.

To inspect the raw samples, capture the sweep's combined output and run
`python3 cores/fes-pc286/sim/reference/idle_clocks.py "$CAPTURES" sweep.log`.
The first differing Ts starts 91 HALTs, one operand read, 116 I/O reads
and eight I/O writes. For the 236 unprefixed `IN AL,00h / HLT` cases the
read starts at T8 in 116 records and T9 in 120. Grouping by set bits in
the fourth prefetched word, which lies beyond HLT, gives these counts.

| Set bits | T8 | T9 |
| --- | ---: | ---: |
| 0–6 | 68 | 1 |
| 7–9 | 48 | 58 |
| 10–16 | 0 | 61 |

The same executable bytes at the same alignment have two observed
timings. Addresses, other bus data and initial registers vary too.
The [capture authors](https://github.com/SingleStepTests/80286#accuracy)
describe repeat checks and possible clock noise. The correlation cannot
establish a cause. Repeat with fixed registers and addresses while
varying only the padding before changing the CPU timing rule.

### Independent check of idle-clock differences

The full sets are disjoint. The MOV-immediate set holds out B8 and
BA through BF. The port set adds E5, E7 and EC through EF. It caught
three errors in DX dispatch, split OUT retirement and address carry.
The strict match count for this set rose from 7,089 to 28,885.

| Capture table | Exact | Extra Ti in RTL | Other |
| --- | ---: | ---: | ---: |
| Original sweep | 81,847 | 216 | 0 |
| MOV r/m | 17,481 | 29 | 0 |
| Other MOV r16,imm16 | 34,830 | 170 | 0 |
| Additional ports | 28,885 | 205 | 1 |
| Additional short branches | 84,506 | 36 | 0 |
| DOS opcodes | 106,806 | 101 | 0 |
| Total | 354,355 | 757 | 1 |

The branch set adds 14 Jcc opcodes, LOOPNE, LOOPE and JCXZ. It exposed
a three-clock error in all 4,601 JCXZ fall-throughs. Their HALT starts
at T14. The 246 taken cases already matched. The count branches now
share the [JCXZ](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=262)
and [LOOP](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=278)
timing of eight clocks taken and four on fall-through. Like Jcc, each
allows two additional clocks after a refill. The default bench checks
queued timing in both directions and [34 offline cases](sim/reference/harris-branches.tsv),
the first taken and untaken example with nonzero displacement per opcode.

The [pin diagnostic](sim/reference/idle_clocks.py) selects raw records
by hash. It checks whether the second fetch address was already on
the pins during the preceding Tc. For those traces it looks for the
first Ts that loses this lead. It flags a change from FFFFFFh or a late
M/IO or COD/INTA change after a code fetch or write. A back-to-back code
fetch whose preceding Tc carries FFFFFFh can also lose the address lead.
A prior operand read can end the lead independently. The rule uses raw
pins. Before replay it predicted 31 discrepancies
at T17 for Jcc and five at T18 for LOOPcc. All 36 matched by hash and
clock. The separate JCXZ errors had no such pin pattern.

Across the six tables both signals lost their lead in 751 records.
Another five lost it on the address alone and two on status alone.
The diagnostic identifies the first differing clock in all 758 records.
For 6B case 3346, the code fetch loses the address lead at T10, two
clocks before the operand read. The other 143 unprefixed 6B captures
using `[DI+disp16]` with the same instruction alignment all start
the corresponding fetch at T11 and the read at T13.

For divide errors the diagnostic stops at the first exception stack write.
All 19 differences occur at operand read Ts before that write. The raw
pins identify all 19 first differing clocks and flag none of the matching
divide-error captures.

E7 case 1100 starts OUT at T8 and records 0000h at T9 with the write
command inactive and AX=F6CAh. The other 19 E7 captures for OUT to port
02h assert the write command. Case 1100 also fails write-data replay.
EF case 4927 and 6F case 332 report C00007h during HALT. A1 is set in
both captures, which signals HALT per the
[Harris 80C286 data sheet](https://www.dosdays.co.uk/media/harris/80c286.pdf#page=34).
The replay checks that bit, and the diagnostic reports the full raw
addresses. Both traces still fail on timing. The pin correlations leave
the cause of the cycle differences open.

Run the following from `sources/misteross` after building the native
bench. Without a log, the diagnostic prints predictions before replay.
Each full replay returns failure on every unresolved difference. The
port diagnostic also reports the E7 write-data discrepancy.

```sh
r=cores/fes-pc286/sim/reference
b=build/sim/fes-pc286-native/obj/Vfes_286
python3 "$r/extract.py" --mov-imm "$CAPTURES" >build/imm.tsv
python3 "$r/idle_clocks.py" "$CAPTURES" --table build/imm.tsv >build/imm.pins
"$b" --mov-imm build/imm.tsv >build/imm.log 2>&1
python3 "$r/idle_clocks.py" "$CAPTURES" build/imm.log --table build/imm.tsv
python3 "$r/extract.py" --ports "$CAPTURES" >build/ports.tsv
"$b" --ports build/ports.tsv >build/ports.log 2>&1
python3 "$r/idle_clocks.py" "$CAPTURES" build/ports.log --table build/ports.tsv
python3 "$r/extract.py" --branch-sample "$CAPTURES" | cmp "$r/harris-branches.tsv" -
python3 "$r/extract.py" --branches "$CAPTURES" >build/branches.tsv
python3 "$r/idle_clocks.py" "$CAPTURES" --table build/branches.tsv >build/branches.pins
"$b" --branches build/branches.tsv >build/branches.log 2>&1
python3 "$r/idle_clocks.py" "$CAPTURES" build/branches.log --table build/branches.tsv
python3 "$r/extract.py" --dos-sample "$CAPTURES" | cmp "$r/harris-dos.tsv" -
python3 "$r/extract.py" --dos-ops "$CAPTURES" >build/dos.tsv
"$b" --dos-ops build/dos.tsv >build/dos.log 2>&1
python3 "$r/idle_clocks.py" "$CAPTURES" build/dos.log --table build/dos.tsv
python3 "$r/extract.py" --divide-faults "$CAPTURES" >build/divide.tsv
"$b" --divide-faults build/divide.tsv >build/divide.log 2>&1
python3 "$r/idle_clocks.py" "$CAPTURES" build/divide.log --table build/divide.tsv
```

These checks measure cold starts for the selected instructions.

JE 2512 and LOOP 3424 both branch to `FFFC`. Only two aligned words fit
before the end of CS. The CPU now spends the missing third fetch slot
idle before dispatch, as recorded on the Harris chip. The directed tests
also check two and four READY waits. A fourth sequential fetch can overlap
the branch, so only the part that keeps the bus busy delays the redirect.

### Timing against 12 MHz machine reports

The [optional comparison](sim/reference/topbench.py) reassembles the
timed regions of four [TOPBENCH suites](https://github.com/MobyGamer/TOPBENCH/blob/ffff934c87f00774aab930f4b5fbc1f91bbc8586/BTSUITES.PAS)
with GNU binutils. After `make sim-fes-pc286-native`, run this from
`sources/misteross`. Set `TOPBENCH` to a local checkout of
[ffff934c](https://github.com/MobyGamer/TOPBENCH/tree/ffff934c87f00774aab930f4b5fbc1f91bbc8586).
The script checks the source, database and assembled instruction digests.

```sh
python3 cores/fes-pc286/sim/reference/topbench.py "$TOPBENCH" \
    build/sim/fes-pc286-native/obj/Vfes_286 \
    --at build/sim/fes-pc286-native/at-bus/Vnative_at_bus_tb
```

All times are microseconds. The [submitted results](https://github.com/MobyGamer/TOPBENCH/blob/ffff934c87f00774aab930f4b5fbc1f91bbc8586/DATABASE.INI)
are from eight systems listed as Intel 80286 at 12 MHz. The XT with
a Breakthrough accelerator is excluded. The bare CPU runs use a fixed
number of waits on fetches and data. The optional AT runs time the
same verified bodies through the motherboard with PIT refresh active
and zero or one RAM wait. Each subtracts an empty control run.

| Suite | CPU 0 waits | CPU 1 wait | CPU 2 waits | AT 0 waits | AT 1 wait | Submitted range |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Memory block operations | 434.25 | 544.08 | 654.25 | 464.17 | 582.92 | 507–641 |
| Effective addresses | 218.50 | 305.00 | 404.67 | 233.42 | 327.83 | 343–424 |
| Opcode mix | 193.67 | 250.42 | 314.42 | 205.25 | 264.50 | 264–337 |
| 3D game instruction mix | 197.42 | 245.58 | 297.42 | 207.00 | 259.92 | 253–291 |

With one RAM wait the AT falls inside the memory, opcode and 3D
ranges. The database records whole microseconds. The opcode fixture models an
unhooked INT 1Ch and the local interrupt procedure with an IRET at
0000:0300. Effective addressing takes 4.4% less time than the fastest
submission. Before correcting MOV timing, `0fb4ab6d4` measured 571.17,
321.08 and 252.42 µs respectively with one wait. These are
isolated instruction streams with a fixed memory layout. Compiler
encodings, timer overhead, refresh and machine setup can differ. The
test omits the DOS harness and video suite and produces no
overall TOPBENCH score. It cannot establish the timing of the lute.

## FES AT/286 system ROM

The FES AT/286 ROM is the default 64 KiB system ROM for the DE10
package and the DE25 HDMI+PR persona. It is assembled for the 80286. Its text POST checks the ISA VGA option ROM, reports base
and extended memory, and starts the first ATA disk. It uses
[GPL-3.0-only](firmware/fes_at286/COPYING) POST code and the existing MIT-licensed
286 reset and BIOS services. The FES VGA/286 option ROM is a separate
GPL-3.0-only binary.

```sh
make -C sources/misteross pc286-fes-bios
make -C sources/misteross sim-fes-pc286-fes-bios
```

The standalone test ROM is `sources/misteross/build/sim/fes-pc286-native/fes-at286/bios.bin`.
DE10 authenticates the protected AT ROM and VGA option ROM with
`de10-firmware.lock`. The DE25 persona checks the same ROM bytes against
`firmware.lock` before synthesis.
The simulation verifies the POST banner in VGA memory, the POST codes on
port 80h, and the boot to the pinned FreeDOS prompt. It then runs the
existing ATA, keyboard, memory, graphics and speaker checks. This target
uses the real-mode AT services. The [Standard Mode experiment](#experimental-protected-mode-entry)
uses a separate CPU configuration.

The ATA BIOS waits for a bounded 16 batches of 65,535 status polls in both
the data and write-completion phases. This allows for a paged backing disk
whose service is delayed while still reporting an error if it does not respond.
`sim-fes-pc286-at-bus` checks the ordinary path and a sector write.
`sim-fes-pc286-at-slow-ata` checks a first disk read delayed by 500 ms and
is part of the native simulation suite. The longer
`sim-fes-pc286-at-timeout` verifies that a disk which never responds returns
an error.

## FES VGA/286 option ROM

The default FES VGA/286 1.00 ROM is the standard ISA VGA companion
for the original AT/286 system ROM. The 32 KiB C0000h option ROM is
assembled with NASM's 80286 instruction restriction and pinned by
`firmware/fes_at286/vga.lock`. It shares the original GPL-3.0-only FES
VGA console, graphics, palette, font and state services with the 486
firmware. Standard VGA modes include 80- and 40-column text, CGA
compatibility, 16-colour planar VGA and mode 13h 256-colour graphics.
The 286 build omits the VESA/DISPI interface and uses only 16-bit registers
and 80286-compatible instructions. The original 486 option ROM remains
byte-identical to its lock.

```sh
make -C sources/misteross pc286-fes-vga
make -C sources/misteross sim-fes-pc286-fes-vga
```

The option ROM initializes VGA text mode during POST. The latter target
boots FreeDOS on the native 80286 RTL with the FES AT/286 system ROM
and FES VGA/286 option ROM, verifies the default board firmware bytes, checks the real VGA prompt and the
VGA BIOS cursor, palette and planar pixel services, and exercises the existing
VGA raster, ATA, keyboard and speaker checks. The DE10 board and DE25 HDMI+PR persona both use the same locked
VGA/286 ROM.

## FreeDOS through the AT disk controller

Run `make -C sources/misteross sim-fes-pc286-at-dos` for the
longer AT fabric boot check. The test ROM installs its own interrupt vectors
and BIOS Data Area. It presents the pinned 360 KiB FreeDOS image as BIOS
drive A. Its read-only INT 13h service converts the image's CHS requests to
LBA and reads the requested sectors through the ATA RTL using 16-bit PIO.
The bench checks the VBR and all 43,863 bytes of `KERNEL.SYS` as each
starts executing. At the FreeCOM prompt it sends key presses and releases
to the AT keyboard controller. The guest BIOS handles IRQ1, translates
unshifted US keys and fills the BIOS keyboard ring. The bench checks all
30 interrupts for `TYPE FESXT.TXT`, the file contents, the additional ATA
reads and the return to the prompt. The simulation maps the image directly
into the ATA backing store.

Run `make -C sources/misteross sim-fes-pc286-at-fixed` for the
partitioned FAT16 test. It builds a private, reproducible disk under
`build/sim` from the pinned Free FDISK MBR, FreeDOS FAT16 boot code
and the 286-compatible kernel and shell from the same floppy. The first
build fetches missing locked sources and NASM. The test uses
`SWITCHES=/F` to skip the startup delay. It checks the MBR at LBA 0,
the volume boot sector at LBA 63 and the loaded kernel before the
keyboard and file-read checks at `C:\>`.

The test BIOS reads drive 80h geometry from the RTC type 47 fields.
Its CHS conversion validates the whole request and destination before
programming the ATA registers, including the high LBA bytes. Both tests
use read-only backing. The 24-bit disk beat address limits this model
to 128 MiB. The fixture has 260 cylinders, 16 heads and 63 sectors per
track.

POST uses the 8042 output port to mask A20 before handing control to
the boot sector. Both drive tests check the mask on entry at 0000:7C00.
Older [EXEPACK loaders](https://www.os2museum.com/wp/exepack-and-the-a20-gate/)
can rely on 1 MiB wraparound when DOS loads them below 64 KiB.
The VGA test exercises the guest's subsequent control of A20.

### VGA, keyboard and speaker through the native AT bus

Run `make -C sources/misteross sim-fes-pc286-at-video` for the integrated
test. It uses the FES VGA/286 option ROM, the VGA RTL and its DDR
model to the FAT16 machine. FreeCOM loads an assembled `ATVGA.COM` from
the disk. The guest verifies that INT 14h and INT 17h return timeout
status for the absent serial and parallel ports. It also checks that
unhandled INT 16h extensions above AH=12h leave AX unchanged. These
include KEYB's keyboard probes, the [DOS Shell callback](https://delorie.com/djgpp/doc/rbinter/id/22/18.html)
on entry and exit, and the [Compaq speed query](https://delorie.com/djgpp/doc/rbinter/id/27/19.html)
used by Norton System Information. Unsupported INT 16h calls in the AT
range still stop the fixture.

The guest issues the [compression ROM query](https://delorie.com/djgpp/doc/rbinter/id/79/23.html)
used by MS-DOS 6.22 ScanDisk. The BIOS has no compression server.
As on the [IBM AT](https://github.com/Gawlas/IBM-PC-BIOS/blob/master/IBM%20PC%20AT/AT%20BIOS%20V3/BIOS2.ASM#L83-L102),
an unknown INT 1Ah function sets carry and preserves the request
registers. With interrupts disabled, the guest then polls INT 1Ah
until the tick count changes and checks IF on return.
CheckIt 2.1 uses this pattern during its hardware scan. The clock
handler allows a pending IRQ0 to run while keeping the tick access
itself atomic. IRET restores the caller's IF.

Civilization sets the BIOS diskette motor timeout at 0040:0040h to 1
and waits for the value to change during its opening animation. As in
the [IBM AT timer handler](https://github.com/Gawlas/IBM-PC-BIOS/blob/master/IBM%20PC%20AT/AT%20BIOS%20V3/BIOS2.ASM#L2296-L2310),
IRQ0 decrements this byte on every tick, including 00h to FFh. On expiry
it clears the four motor bits before calling INT 1Ch. The guest tests
the countdown even on an ATA boot with no floppy controller present.

The fixed-disk INT 13h handler moves whole paragraphs from BX to ES
when the segment can represent the resulting address. This lets the
DOS boot loader transfer a contiguous buffer even when the original
offset would wrap. The handler restores ES and BX on return.
The guest writes two sectors from an odd address into the unused gap
before the partition, then reads them back into a different buffer.
Both calls use far pointers whose original offsets would wrap. The bench checks the 512 PIO writes, all 128 backing
addresses and their data, and the idle gap between sector commands.
Invalid CHS and segment overrun requests must leave the disk untouched.
The guest checks the AT model byte (FCh at FFFF:000Eh), queries the
installed 3 MiB of extended RAM and checks the 8042 A20 gate against
a low-memory alias. It copies a word
through the odd address 110003h and back into the HMA with INT 15h/AH=87h
and verifies rejection of a short descriptor. It copies a word from the
active interrupt frame and checks that writing there is rejected.
In mode 13h it writes and reads back two VGA palette entries with
REP OUTSB and REP INSB. It fills the screen, writes an odd word across
a dword boundary and reads the bytes back. The bench checks every pixel of a completed 320 by 400
raster with doubled scan lines, PIT2 output after a count-only reload,
two speaker gate updates and all 42 keyboard controller reads. The
guest verifies F4, extended Right, Ctrl+S, Shift+S and plain s. It
then checks Alt+F, holds right Alt while releasing left Alt, checks
Alt+F4 and Alt+1, and verifies that a plain f prints after release.

To run the saved-game probe on this board, use a private bootable
260 × 16 × 63 FAT16 disk with an existing save and `C:\ULTIMA6\GAME.EXE`.
The shell must start at `C:\>`. The board can run `FDXMS286.SYS` with
`DOS=HIGH` in the HMA. The game and driver are separate local inputs.
The BIOS reserves 1 KiB of the 640 KiB conventional memory for the EBDA.
It implements INT 15h/AH=87h with the 286's LOADALL and REP MOVSW,
saving and restoring both the state buffer and the A20 gate. The BIOS
bounds each move to RAM and protects the EBDA, state buffer and caller's
descriptor table. It allows FreeCOM to save memory containing the active
interrupt frame but rejects writes to that frame. All copy traffic uses
the CPU bus.

The [Intel LOADALL note](https://www.pcjs.org/documents/manuals/intel/80286/loadall/)
gives two clock counts, 195 and 190. The model uses 195 plus READY waits.
The placement of idle clocks needs measurement. Tests check all 51 word
reads with zero, one and seven waits, independent 24-bit segment bases,
odd instruction fetches and the final byte of a segment. LOADALL accepts
full 64 KiB real-mode data segments, a writable (92h/93h) or read-only
(9Ah/9Bh) CS cache and the default interrupt table. MS-DOS 3.30 RAMDrive
1.19 uses an access byte of 82h for all four segment caches during
extended-memory transfers. The real-mode LOADALL path accepts this value
as writable. A far transfer reloads CS. Unsupported tables stop execution.

The real-mode state save used by HIMEM includes SMSW, SGDT and SIDT.
SMSW returns FFF0h at reset. LOADALL can change the three low control
bits above PE and the global table base and limit. On the default build
the interrupt table stays at 000000h with limit 03FFh. The table stores write a limit, a
24-bit base and FFh in three words. Directed tests check the results,
lane order, odd addresses, HOLD, READY and segment limits. Their timing
has no hardware replay yet. The [protected entry test](#experimental-protected-mode-entry)
uses a separate CPU configuration.

```sh
make -C sources/misteross sim-fes-pc286-at-game \
    PC286_GAME_DISK=/absolute/path/to/boot.img \
    PC286_AT_KEYS=cores/fes-pc286/sim/ultima6-lute.hid PC286_AT_CLOCKS=379000000
```

The [lute script](sim/ultima6-lute.hid) allows time for the opening battle
with the PC speaker enabled and AdLib music off. It sends F4 for Iolo,
then U, Tab, Right and Enter to select his lute, followed by 6, 1, 6, 1.
Different startup times or inventory layouts may need a different script.
Omit `PC286_AT_KEYS` for live input only.

The test types `cd \ultima6` and `game.exe` through the AT keyboard.
Both the budget and the optional script use guest clocks from the
`C:\ULTIMA6>` prompt, before the launch command. Each script line gives a
decimal guest clock and a hexadecimal USB HID usage, such as `215000000 3d`
for F4. The controller handles both make and break. The BIOS translates
unshifted US characters, F1 through F10 and navigation keys. For letters
in the script, the high byte can hold the USB modifier mask 01h (left Control) or 02h
(left Shift). For example, `0116` sends Ctrl+S and `0216` sends Shift+S.
Each chord sends four physical key events to the controller. These values
differ from the diagnostic BIOS words below.

The board also accepts left and right Alt as physical keys. The BIOS
tracks both sides in the [BIOS data area](https://noami.us/helppc/tables/bios_data_area.html)
and reports Alt held through INT 16h/AH=02h while either remains down.
Following the [AT keyboard handler](https://github.com/Gawlas/IBM-PC-BIOS/blob/master/IBM%20PC%20AT/AT%20BIOS%20V3/KYBD.ASM#L3350-L3428),
Alt+letter returns the scan code in AH and zero in AL, even with Shift
or Ctrl held. Alt+F1 through Alt+F10 use scans 68h through 71h. Alt+1
through Alt+= on the number row use 78h through 83h. The BIOS does
not implement decimal input through Alt and the numeric keypad.

A fresh `capture.*` directory under `build/sim/fes-pc286-native/video`
holds `last-frame.ppm` and `speaker.csv`. The latter records port strobes
and speaker changes on the 100 MHz fabric timeline along with completed
guest clocks. The runner rejects unfinished input, a return to text mode
and missing or uniform pictures at the budget. Reaching that budget alone
cannot establish that the game is playable. Check the screen and audio
for the intended commands.

Set `PC286_AT_PROGRAM=ultima6.exe` to start the full game launcher instead
of `game.exe`. To play interactively, set `PC286_AT_INBOX` to an empty
regular file. Append a hexadecimal USB HID usage per line, without a
timestamp. For example, `printf '3d\n' >>keys.txt` sends F4. The live
and timed key sources can be used together. Finish any scheduled keys
before appending `stop` on a line of its own.

The AT bench opens the supplied disk read-only. Guest ATA writes update its
private RAM copy. To keep a save, set `PC286_AT_SAVE` to a new image path,
send `0116` for Ctrl+S, confirm the save with `1c` for Y, wait for play
to resume and then send `stop`. The bench waits for the BIOS disk service and ATA store engine to
finish. Only an explicit stop after guest writes exports the copy. A
timeout or an existing file cannot replace an image. The ordinary floppy
and fixed-disk boot checks still reject writes.

## Using the experimental DE10 core

The `fes.pc286` package runs a 12 MHz 286 with experimental protected mode,
4 MiB RAM,
VGA, a keyboard, a PC speaker and one writable ATA disk. Drive A reports an empty
1.44 MB drive. The fixed disk parameter table follows CMOS geometry. Full-system timing is provisional. The
[physical comparison](https://github.com/fes-system/fes/issues/254)
tracks the remaining Ultima VI lute and port 61h measurements.

From `sources/misteross`, create a fresh, bootable FreeDOS image with
GNU x86 binutils, NASM, mtools and Python.

```sh
make pc286-dos-disk
cp -n build/sim/fes-pc286-native/pc286.img "$HOME/pc286.img"
```

The builder creates local images under the ignored `build/` directory.
Choose another `PC286_DOS_DISK=build/another.img` to make a fresh one.
The disk uses a FAT16 partition starting at sector 63
and includes `LUTE286.COM` and `WARM286.COM`. To add files before the
first launch, use `mcopy -s -i "$HOME/pc286.img@@32256" /path/to/U6 ::`.
Use a FogCast host and DE10 software bundle with support for ATA disks
without machine settings. Import the package and disk with the local
host CLI. Substitute the returned package and media IDs in the last
command.

```sh
fogcast --api http://127.0.0.1:8787 --json core-install /absolute/path/to/core.fcore
fogcast --api http://127.0.0.1:8787 --json core-hard-disk-install "$HOME/pc286.img"
fogcast --api http://127.0.0.1:8787 --json core-entry 'FreeDOS 286' PACKAGE_ID hard-disk MEDIA_ID
```

Launch **FreeDOS 286** from the library. Wait for `C:\>` on the VGA
display. Type `DIR` or run `LUTE286`. Stop through FES to save disk
changes. Relaunch the same entry to restore them. FES keeps the base
image immutable. The experimental catalog entry is under **Show all cores**.

On a configured DE10 build host with the locked Yosys install, Quartus
Lite 17.0.2, Verilator and a clean checkout, build with
`make build-fes-pc286 CACHE_ROOT=/path/to/cache`. The
[producer](../../scripts/build_fes_pc286_quartus.py) verifies the board
firmware lock and the scheduled CPU, then checks two independent
elaborations, TimeQuest reports and matching RBFs before exporting
under `build/packages`. The disk stays separate from the package.
Passing these checks does not establish physical kit acceptance.

## DE10 system diagnostic

`make -C sources/misteross sim-fes-pc286-system` runs the integrated
[system](rtl/pc286_system.sv) with a host driving the GP mailbox,
all three DDR ports and a separate pixel clock. It verifies the complete
disk CRC before releasing the CPU, checks memory clearing and waits for
the FreeDOS prompt in VGA text memory. It sends keys through
the event port and runs ATVGA. The test checks the presented white
field, nonzero speaker PCM, sector contents, dirty and saved states,
and quiescence after the host stops execution. It does not exercise
the physical HPS bridge, PLLs or HDMI transmitter.

To fit a new diagnostic with a Yosys build containing Slang and Quartus
Lite 17.0.2 on a configured build host, run from `sources/misteross`.
Use a fresh project directory on each run.

```sh
make pc286-de10-timing PC286_PROJECT=build/pc286-de10 PC286_YOSYS=yosys
```

This builds the project, runs `pc286-de10-lockstep`, then runs Quartus
through the local lease and checks TimeQuest. The check rejects a missing
clock, an unexpected frequency, incomplete setup or hold coverage on
the three PLL clocks and negative multicorner timing. Use
`pc286-de10-project` for elaboration alone.

The [project generator](../../scripts/pc286_diagnostic.py) elaborates the
CPU with Slang and the board with the Verilog frontend. The DE10 shell
is compiled directly by Quartus. A successful compile alone cannot
establish timing. Inspect all corners of `top.sta.rpt`. The diagnostic
has no package identity, seal or install target.

### One CPU transition per guest clock

The [scheduler](../../scripts/pc286_pipeline.py) maps one active edge
of the same native CPU used in simulation. The [wrapper](rtl/pc286_pipeline.sv)
samples READY, data, INTR and HOLD at each 12 MHz guest edge. With a
100 MHz fabric, successive guest edges are eight or nine clocks apart.
The wrapper holds the sample and old CPU state for six intermediate
edges and commits the next state on the seventh. Reset follows the same
path. Only one guest transition can be in flight.

The scheduler groups the LUTs by depth and registers connections
between groups. Shorter paths can settle early. A separate check
reads the graphs before and after scheduling. It starts every added
register with an independent unknown value, then compares the ordered
LUT expressions for every state input at commit and every output
directly from committed state. This checks the transformation of
the mapped logic. It cannot establish the timing of a physical 286.

The board needs the entire Tc interval to return READY. The transfer
signal therefore opens on the guest edge ending Ts, using the descriptor
already available on that edge. The [lockstep bench](sim/pc286_lockstep.sv)
compares the transfer window, completion and HLDA on every fabric
clock and the registers and bus phase at guest edges. It also checks
early READY on the second interrupt acknowledge, split transfers,
HOLD, ATA reads and the 183-fabric-clock port B read-to-write interval.

On DE10 the DDR path has only eight or nine fabric clocks to respond
once the configured AT waits have elapsed. Fetching every word from
external DDR reduced LUTE286 from 17,598 increments per BIOS tick in
simulation to 12,355 on Kit A at `8caa237fe`. The PIT kept running while
the processor waited for data.

The [RAM endpoint](rtl/pc286_memory.sv) now retains 1,024 aligned
16-byte lines in FPGA RAM behind the wait-state logic. Repeated reads
can finish within Tc. Each store still waits for DDR acceptance and
updates the matching bytes in a resident line. Clearing RAM at launch
invalidates the lines. ROM, VGA and disk traffic bypass this storage.
Misses and stalled writes can still extend a bus cycle. Run
`make sim-fes-pc286-memory` for the slow DDR, partial write, alias,
eviction and restart cases.

That target also runs a CPU memory-path test with a cold instruction
stream and repeated reads and writes to one data line. It compares two
DDR response latencies, checks that the slow response adds fetch waits,
and checks the cached data reads and write-through result.

For a longer check, run the full system bench with the scheduled CPU
from the same project. This replaces the native simulation CPU with
the generated one and drives the real AT logic from its bus pins.

```sh
make sim-fes-pc286-system PC286_SYSTEM_STEP=build/pc286-de10/pc286_step.v
```

With the `a74307b48` RTL, the scheduled and native system runs
printed the same 14 checkpoints, including the disk CRC at clock
17,893,949 and 691,140 bright active pixels. A separate lockstep
run checked the CPU through the FreeDOS ATA boot, all 30 keyboard
interrupts for `TYPE FESXT.TXT` and the return to the prompt.

### Cyclone V fit history

Quartus Lite 17.0.2 on the 5CSEBA6U23I7 passed the diagnostic clock
checks with the RTL from `a74307b48`. The table uses the same clocks,
constraints and device throughout. The two decoder experiments were
discarded.

| Trial | ALMs | Worst system setup slack | System TNS at that corner |
| --- | ---: | ---: | ---: |
| `66f2c485d` | 11,174 | −15.555 ns | −30,602.248 ns |
| Parallel prefix decode | 11,489 | −16.109 ns | −30,797.877 ns |
| Registered decode between CPU enables | 11,069 | −14.861 ns | −28,722.297 ns |
| Scheduled CPU, `9d277f716` | 14,281 | −2.960 ns | −520.597 ns |
| Scheduled CPU and AT path changes, `6a317ebf1` | 14,781 | +0.462 ns | 0 ns |
| Sampled grants and count branches, `a74307b48` | 14,817 | +0.517 ns | 0 ns |

At 100 °C the original fit had 5,390 failing setup endpoints. Its
longest path runs from the partial instruction count through the
decoder and bus controls to the memory address. RTC readback into the
CPU, disk CRC and VGA scanout also missed timing. In the staged
experiment, the original and registered decoders agreed on every CPU
enable in the bus and system simulations. The worst path moved to RTC
readback into the register file. At −40 °C the staged design still
had 4,882 failing setup endpoints.

Scheduling the whole CPU transition exposed paths in the AT devices.
The RTC decimal conversion, CRC and mouse scaling now use parallel
calculations. The design uses the scanline lookahead from main and
maps the VGA request FIFO to registers in the PC286 project. The fit
uses speed optimization and physical synthesis. There is no multicycle
exception on the CPU.

The `a74307b48` CPU graph had 27 LUT levels, grouped four levels at a time,
with 6,539 added registers. The transition check compared 1,813 state
bits and 99 output bits. The entire fit used 18,981 registers and 180
RAM blocks. Worst setup slack on the 100 MHz clock was +0.796 ns at
100 °C and +0.517 ns at −40 °C. Across all clocks and corners the
minimum hold slack was +0.079 ns, recovery +1.300 ns, removal +0.431 ns
and pulse width margin +1.122 ns.

TimeQuest still lists two unconstrained input ports and 34 output
ports. The result covers the internal clocks. Board qualification
requires external I/O coverage, a sealed package and a kit test.

## FreeDOS and the diagnostic game fixture

The native simulation runs the unmodified FAT12 boot sector from the
[existing FreeDOS 1.4 XT floppy fixture](../fes-pcxt/firmware/hardware-dos.json).
An original [test ROM](sim/bootstrap.S) starts at `FFFFF0h` and hands off to
the sector preloaded at `0000:7C00`. The real loader relocates its 512 bytes,
sets up its disk parameters, searches the FAT filesystem through guest
`INT 13h` calls and reaches `0060:0000`. The test independently extracts
`KERNEL.SYS` with mtools and compares all 43,863 bytes in guest RAM.
The loader issued 95 one-sector reads. The kernel's initial mover also
executes, copies 43,829 bytes to an overlapping lower segment and jumps into
the relocated bootstrap. The test checks those bytes independently. The
bootstrap then unpacks the kernel in place, calls `INT 12h` for the
conventional memory size, and copies the unpacked image into high
conventional memory. The test compares that copy outside the live stack
and checks that the original kernel executes at `909F:95B5`.

The kernel initializes its drivers and loads and runs the original
`COMMAND.COM`. At the first `A:\>` prompt, the test queues
`TYPE FESXT.TXT` through the BIOS keyboard ring. It verifies a new disk
read, the expected file contents on the guest console, and a second prompt.

The test ROM's video, disk, keyboard and RTC services are diagnostic. Disk
reads use a read-only byte stream. The testbench advances the BIOS tick
counter on the nominal guest clock so FreeDOS's startup-menu timeout can
expire, without emulating the actual PIT/PIC interrupt path. Guest
instructions transfer disk data through the local bus and restore flags
with `IRET`. The console captures BIOS text, not a graphics raster. This
boots DOS on the CPU and exercises a command, but is not an AT motherboard
or system timing test.

Directed tests cover odd memory words, real-mode software and maskable
interrupt entry, the two INTA cycles, HLT wake, signed and unsigned
multiply/divide and divide errors,
repeated scans, the integer ALU and flags, and stack and control transfers
with memory operands. A guest handler interrupts a repeated string operation
during its second element. It observes a completed word even for an odd
address with READY waits. Tests check the stacked IP, remaining count,
indices, flags and every transferred byte after IRET, including a comparison
that ends the repeat just as the interrupt arrives. These tests are functional coverage for new
instructions, not silicon cycle signoff.

## Private Ultima VI bring-up

The opt-in game bench keeps the FreeDOS floppy as the boot disk and attaches
a user-supplied FAT16 hard-disk image with `ULTIMA6\ULTIMA6.EXE`. The image is
opened read-only. For the speaker workload, prepare a separate image with
music disabled. The bench does not modify game configuration or ship any
game bytes.

```sh
make -C sources/misteross sim-fes-pc286-game PC286_GAME_DISK=/absolute/path/to/game.img
```

The guest enters the game from FreeCOM. The BIOS disk and keyboard paths
are still diagnostic. The fixed-disk image opens for reading and guest
writes update its in-memory copy, which lets the game create a character
for the session. The floppy stays write protected. The BIOS test checks a
fixed-disk sector write and readback and the rejected floppy write.
VGA I/O and memory use the existing FES VGA RTL and
DDR model. The standard FES VGA/286 BIOS is built from the pinned GPL-3.0-only
source with 80286-compatible instructions. The PIT and
port B use the existing AT RTL behind the ISA sequencer. The timer drives
IRQ0 through the PIC to the native CPU, so the guest BIOS handles it instead
of the host injecting ticks. The built-in timer and speaker probes exercise
both paths with the native CPU before the game. The AT boot ROM initializes
PIT channel 2 to mode 3 with a low-byte then high-byte reload. The speaker
probe boots through that ROM and checks that a guest count-only reload
produces the carrier Ultima VI needs.

Run `make -C sources/misteross sim-fes-pc286-at` for the same timer and
speaker path and a full FreeDOS boot with no private disk. The test verifies
IRQ0 delivery, guest timer interrupt dispatch and the same FreeCOM file read.
The AT fixture connects the 8042 A20 output to memory and verifies the HMA
alias and both extended-memory BIOS calls. The fixture reports 4 MiB total
and implements INT 15h block moves through its memory model. A private
`PC286_FLOPPY` can load a 286 XMS driver and `DOS=HIGH` while keeping the
same underlying FreeDOS kernel. The copy service has diagnostic timing.

The private run is a bounded diagnostic, not a passing title or gameplay
test. It reports the guest stop and writes the last captured raster under
`build/sim/fes-pc286-game/` in misteross. That directory also holds the live
timestamped trace of PIT count and control writes at `42h` and `43h`, port
`61h` reads and writes, and speaker edges. The probe flushes the trace at
each progress report and at exit. `PC286_GAME_CLOCKS` sets the number of
guest clocks after the FreeDOS prompt test. To drive the guest keyboard, set
`PC286_GAME_KEYS` to a local script with a decimal guest clock and a hexadecimal
BIOS key word on each line, in clock order. For example, `90000000 011b` queues Esc at the same
clock used in the progress log. The probe records the clock and guest PC of
each injection. The BIOS keyboard ring supplies the keys to guest software.
`PC286_GAME_PROGRAM` defaults to `ULTIMA6`. Use `GAME.EXE` to test the
play executable directly against an existing save on the private image.

Set `PC286_GAME_RAM_WAITS` to add guest READY wait clocks per RAM bus beat
when comparing board timing. The default is zero. The probe applies it after
the FreeDOS prompt check, before launching the game, so the comparison starts
from the same DOS state. It covers instruction and data accesses in
conventional and extended RAM after A20 translation. VGA, ROM and I/O keep
their own timing.

For interactive testing, create an empty local file and pass its path as
`PC286_GAME_INBOX`. Once the game screen is visible, append one hexadecimal
BIOS key word per line. For example, `printf '%s\n' 011b >>keys.txt` sends Esc.
The probe logs each key when it enters the BIOS ring. Append `stop` on its
own line to finish the run and flush the last frame and speaker trace.
To keep saves, set `PC286_GAME_SAVE` to a new disk image path when launching
the probe. Save in the game and wait for it to return to play before sending
`stop`. The probe exports the modified disk to that path when it stops.
The export preserves any existing file at that path.

### Ultima VI lute capture

Run the analyzer from `sources/misteross`. The reference arguments are
optional. A second trace must use the same save and key sequence. The
frequency arguments specify acquisition clocks in Hz. Both default to
the simulation fabric's 100 MHz.

```sh
python3 cores/fes-pc286/sim/lute_trace.py "$RUN/speaker.csv" \
    --wav "$RUN/lute.wav" \
    --reference "$REFERENCE/speaker.csv" --reference-hz "$SAMPLE_HZ"
```

Use `--wav` for an optional listening copy. It creates a new 48 kHz mono
file from the speaker edges between the first reload and last disable.
It preserves the original pauses, removes DC and filters the carrier.
The pitch measurement uses the original digital trace. A silent speaker
remains silent even when the game toggles port B.

The CSV header is `guest_tick,fabric_clock,event,value`. Record cumulative
CPU clocks, acquisition sample index, event and decimal value. If only
the acquisition clock is available, leave the first column empty on every
row. The tool then reports microseconds and omits CPU clock deltas. Supply
`pit42_write`, `pit43_write`, `port61_read`, `port61_write` and digital
`speaker` transitions on a common timebase. For hardware, capture the same
ISA strobes and speaker logic, including the final disable edge. Record
board, CPU, actual clock, chipset and wait settings alongside the trace.
The station must probe the speaker line to distinguish silence from missing
instrumentation. The analyzer estimates pitch separately from the port
gate and from the speaker signal.

Before subtracting a reference in capture order, the tool checks the
SHA-256 of each sequence of 2,001 port B writes masked to bits 1 and 0.
The hash includes the final disable. Upper bits such as the refresh
toggle can differ between machines. The timing statistics exclude that
last read/write pair. They include the median read-to-write interval
and the mode, median, mean and 95th percentile of the 1,999 intervals
between loop writes. The tool exits with 1 for no notes and 2 for an
invalid trace, interrupted window or different gate sequence.

#### Compare a speaker recording

A WAV recording can establish audible pitch even if there is no bus
capture. Use the same key and sound settings, with background music
disabled. Keep the original playback speed. Identify the DOS build,
board, CPU, clock, chipset, memory waits and turbo setting. A sound card
recording of the soundtrack cannot establish the PC speaker note.

The analyzer accepts 16-bit mono or stereo PCM at 12 kHz or higher.
It averages stereo channels. Mark a stable 40 ms to 1 s span of one note
without speech or other music. Each window specifies the one-based note
number **in the simulated trace** and the start and end seconds **in the
recording**. For example, with 6, 1, 6, 1 in the trace and two isolated
notes from the same keys in the recording, adjust the times as needed.

```sh
python3 cores/fes-pc286/sim/lute_trace.py "$RUN/speaker.csv" \
    --reference-wav speaker.wav --window 1:1.215:1.275 --window 2:2.310:2.370
```

`audio_reference.comparisons` reports both estimates and trace minus
recording in Hz and cents. A positive delta means the simulation is
sharp. Noise, harmonics or resampling can bias a short window. Repeat
measurements on several notes. The WAV supplies no ISA or gate timing.

#### Standalone DOS probes

Build the [speaker probes](sim/warm286.S), [CPU and BIOS probe](sim/frame286.S)
and [XMS memory test](sim/xms286.S)
with GNU binutils for x86 from `sources/misteross`. None needs game files.

```sh
make pc286-probes
```

##### FRAME286

Copy `build/sim/fes-pc286-native/FRAME286.COM` to a test disk and run
it under real-mode DOS at 12 MHz with the standard timer rate. Look for
`FRAME286 PASS SMSW ENTER LEAVE XLAT AAM PUSHA POPA AAD DAA DAS AAA AAS TICKS` and
exit code 0. Failure returns 1 and identifies the stage.

1. Check real mode, a level-zero frame and a nested level-three display.
   Verify both caller locals and the restored SP and BP.
2. Look up 45 in a byte table, split it into decimal digits, save and
   restore them on the stack, then recombine them. Check packed and
   unpacked decimal carry and borrow in both directions.
3. Call INT 1Ah with AX=B001h, CX=4D52h, DX=4349h and CF clear.
   Check for carry set and the three registers unchanged. Then poll
   INT 1Ah with interrupts disabled. Check that the BIOS tick advances
   within 8,192 calls and each call restores IF clear. Set the diskette
   motor timeout at 0040:0040h to 2. On three successive IRQ0 ticks check
   for 1, 0 and FFh. The four motor bits in 0040:003Fh must clear on
   expiry, preserving the upper nibble and the status byte at 0040:0041h.
   The test restores the original bytes. Run it with the diskette drive
   idle.

##### XMS286

Copy `build/sim/fes-pc286-native/XMS286.COM` to a writable test disk.
Start real-mode DOS with a 286 XMS manager and at least 256 KiB free
in one block. Run `XMS286 > RESULT.TXT` and check for
`XMS286 PASS 256K alloc move verify free` and exit code 0.
The test allocates one block, copies 2 KiB to offset FF00h, then
copies it within XMS to 2FE00h. Both moves cross 64 KiB boundaries.
It overwrites the original with the inverse pattern and reads both
regions back separately, compares every word and frees the block.
The addresses are offsets in the allocated block, not physical addresses.

On failure the program returns 1 and prints the stage. Stage 1 is XMS
detection, 2 allocation, 3 upload, 4 the XMS-to-XMS move, 5 overwrite,
6 and 7 readback of the original and the copy, and 8 release. A transfer
or comparison failure also attempts to release the allocation.

##### Speaker probes

Copy `build/sim/fes-pc286-native/LUTE286.COM` and `WARM286.COM` to a
12 MHz AT. Use real-mode DOS, the standard BIOS timer rate and an idle
speaker. Run each separately. Record the printed line, speaker audio
and machine details listed above. Both probes temporarily chain
INT 1Ch, use PIT channel 2 in mode 3 with divisor 60, and exit with the
speaker gate off and the original interrupt vector restored. They leave
the new channel 2 divisor in place. They make no disk writes.

| Field | Guest measurement |
| --- | --- |
| C | Calibration iterations in one BIOS tick |
| E, O | Completed 512-iteration delay blocks at even and odd code addresses |
| Q | Completed 512-iteration compare-first blocks at an even code address |
| N | Integer delay count, C divided by 1,000 and rounded down |

Each block test spans four ticks and completes its last block, so keep
the raw counts. IRQ and block overheads contribute. Each tone has 2,000
port B updates and a final disable. `--probe warm286` and `--probe lute286`
verify the exact gate sequence and number of notes on a CSV trace.

##### LUTE286

The four bursts use a 16-bit phase accumulator and falling threshold
based on the [FES U6CAL3 benchmark](../../../../docs/validation/2026-11-15-pc386-u6-lute-pitch-cause/summary.md).
For every pass, increase phase by 2,620 for key 6 or 1,558 for key 1,
open the gate if the unsigned phase exceeds the threshold, then reduce
the threshold by 20. Both words wrap. Each burst starts at zero phase
and threshold 20,000. The order is 6, 1, 6, 1. This runs the loop in
isolation with DOS timer interrupts and no graphics or game logic.

At one RAM wait, changing the refresh timing moved the median port
write interval from 560 to 570 clocks. Correcting queued LOOP reduced
it to 568. The median read-to-write time stayed at 22 clocks in every
run. Each trace passed all 8,004 gate checks, including disables.

| CPU | C | E | O | Q | N | Four speaker pitches in Hz |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| Earlier model, `66f2c485d` | 17,927 | 222 | 213 | 137 | 17 | 861.71, 514.24, 861.72, 514.13 |
| Sampled HOLD, `64f30c715` | 17,598 | 218 | 208 | 135 | 17 | 848.95, 504.64, 849.34, 504.60 |
| Count branches corrected, `a74307b48` | 17,598 | 218 | 208 | 135 | 17 | 852.49, 506.53, 852.20, 506.59 |

Interrupt phase and code layout can vary. Compare the same program
on both machines.

A sensitivity check used a test copy of LUTE286. Changing the
divisor in `movw $1000, %bx` to 975 changes one byte without moving
the loop. On the same simulated FreeDOS system the first four fields
were unchanged and N rose to 18. All gate values matched. The mean
write interval rose from 567.91 to 591.87 clocks on key 6 and 567.96
to 591.98 on key 1. Mean speaker pitch dropped from 852.34 to
815.29 Hz (4.35%) and 506.56 to 485.90 Hz (4.08%) respectively.
The normal probe and the game still use the original calibration.

##### WARM286

This control plays three bursts of a 32-pass square envelope. Compare
it only with other WARM286 runs.

With one RAM wait on `a74307b48`, FreeDOS printed
`WARM286 C=17597 E=00218 O=00208 Q=00135 N=00017`. All 6,003 gate
values matched. The speaker frequencies were 792.42, 792.32 and
792.50 Hz. The median port write interval was 474 guest clocks.

The 12 MHz NEAT simulation on `66f2c485d` ran the same binary under
FreeDOS with two 82C212 DRAM settings. The second test selected zero
waits after DOS started. Each row matched all 6,003
expected gate values including the three final disables.

| RAM waits | C | E | O | Q | N | Three measured speaker frequencies (Hz) |
| ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 1 | 17,927 | 222 | 213 | 137 | 17 | 801.89, 801.70, 801.69 |
| 0 | 21,827 | 270 | 256 | 171 | 21 | 804.75, 804.82, 804.76 |

The zero-wait run used the same COM file in the game's DOS environment.
The first run used the standalone disk below. The calibration count
moves by nearly 22% while the control tone moves by less than 0.4%.
Capture the printed line along with the sound.

The earlier AT simulation printed
`WARM286 C=22713 E=00285 O=00270 Q=00178 N=00022` on both CPU revisions
`7f240eb9a` and `67a9a3102`. Both runs returned to the command prompt.
All 6,003 writes per run had the expected low two bits. The speaker
signal measured 826.6 Hz for each of the three 75.62 ms tones. Comparing
the rendered WAV back to the digital trace agreed within 0.3 Hz.

To repeat without a game, first build the COM above. Run these commands
from `sources/misteross` in a shell with `set -e`. The AT runner expects a
directory called `ULTIMA6` after AUTOEXEC returns, so this creates an
empty directory on a fresh fixture. The inbox stops the run there.

```sh
make pc286-video-build pc286-probes
b=build/sim/fes-pc286-native
probe=LUTE286  # or WARM286
w=$(mktemp -d "$b/probe.XXXXXXXX")
cp "$b/video/bios.bin" "$b/video/vgabios.bin" "$w/"
python3 cores/fes-pc286/sim/build_fixed.py --download --output "$w/pc.img"
mcopy -i "$w/pc.img@@32256" "$b/$probe.COM" "::$probe.COM"
printf '@ECHO OFF\r\n%s\r\nVER\r\n' "$probe" >"$w/AUTOEXEC.BAT"
mcopy -o -i "$w/pc.img@@32256" "$w/AUTOEXEC.BAT" ::AUTOEXEC.BAT
mmd -i "$w/pc.img@@32256" ::ULTIMA6
printf 'stop\n' >"$w/stop"
PC286_AT_INBOX="$w/stop" "$b/video/obj/Vnative_board" "$w" "$w/pc.img" 3000000 ''
python3 cores/fes-pc286/sim/lute_trace.py "$w"/capture.*/speaker.csv \
    --probe "$(printf '%s' "$probe" | tr A-Z a-z)" --wav "$w/control.wav"
```

#### Native AT results

On `a74307b48` the integrated 12 MHz AT booted FreeDOS with FDXMS286
and `DOS=HIGH` from FAT16. It loaded the character from the launcher
test, reached the opening fight and used the [lute sequence](sim/ultima6-lute.hid)
through the 8042. The PC speaker was selected, with background music
disabled. The game, save and disk stay private.

At one DRAM wait, a local logging hook in the simulator observed
17,598 consecutive increments to the game's calibration word and
a final write of CAL=422. Integer division by 24 gives 17 delay
iterations. The game was 402 increments short of the next threshold
at 18,000. The [isolated sweep](#refresh-phase-and-calibration)
varied by just one increment across refresh phases.

The earlier model on `66f2c485d` counted 17,927 and stored CAL=430,
also selecting 17. A separate boot on that revision set the DRAM
wait bit to zero from DOS, then ran WARM286 and the game. The game
counted 21,828, stored CAL=523 and selected 21. Only the one-wait
runs continued through the four notes.

The replay ran for 379,000,000 clocks after launch, with 62 keyboard
reads, 2,077 frames and no video underflows or drops. Both runs used
the same disk, firmware and input script. The guest played 6, 1, 6, 1.
All 8,004 port `61h` writes matched the earlier run and LUTE286 on
the low two bits. The largest difference in speaker pitch between
the game and the new probe run was 1.26 Hz.

Each row averages two notes. Gate Hz uses bit 1 of port `61h`.
Speaker Hz uses the digital PIT-gated output. Both include the final
disable. Timings are guest clocks. Each note has 2,000 read/write
pairs and 1,999 write intervals before the separate disable pair.

| CPU | Key | Speaker Hz | Gate Hz | Median read to write | Median between writes | Mean between writes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Earlier, `427d0301c` | 6 | 860.55 | 861.41 | 22 | 560 | 560.51 |
| Earlier, `427d0301c` | 1 | 513.73 | 513.92 | 22 | 560 | 560.44 |
| Revised, `a74307b48` | 6 | 851.20 | 850.53 | 22 | 568 | 568.24 |
| Revised, `a74307b48` | 1 | 506.63 | 507.01 | 22 | 568 | 567.94 |

At 12 MHz, 22 clocks take 1.83 µs and 568 clocks take 47.33 µs.
The 95th percentile between writes rose from 568 to 580 clocks on
each note. The longer intervals lowered the two pitches by 1.09%
and 1.38% with the game selecting the same delay count.

Compared with the [12 MHz 86Box interpreter](#isolated-port-timing-at-12-mhz)
with three-clock memory and its own calibration, the revised gate
rates are 2.13% and 2.21% lower. When both use 17 delay iterations
the differences grow to 6.41% and 6.28% respectively.

The revised speaker frequencies are 11.61% and 11.67% below the
[12.5 MHz 86Box Award SCAT recording](../../../../docs/validation/2026-11-14-pc386-u6-u7-reference/summary.md#pitch-result).
Both fall outside that study's ±5.9% band. That recording uses a
different chipset, memory timing and clock. Neither comparison is
a measured error against a physical 12 MHz 286.

##### Walking after combat

An earlier test before the sampled HOLD change used a separate private
disk copy with a post-combat save prepared in DOSBox
through normal game controls, with sound turned off. All measured play
ran on the native 12 MHz AT from a fresh FreeDOS boot. The simulator
delivered 100 taps, one every 1,200,000 guest clocks. The sequence
repeated Down, Right, Up, Left from clock 180,000,000 after launch.
There were no speaker edges during this run.

The observer matched the starting party and 24 further actor positions
from the save to a single table in guest RAM, then sampled the
[Avatar's packed coordinates](https://github.com/scummvm/scummvm/blob/master/engines/ultima/nuvie/actors/actor_manager.cpp#L98-L126)
every millisecond. It counted moves to adjacent tiles with no change of
level and required a stable position for two samples. There were
21 steps in ten seconds, or 2.10 steps/s. The median interval was
474 ms (2.11 steps/s), and the first-to-last rate was 2.07 steps/s.
One further step arrived 85 ms after the window ended.

The [earlier 12.5 MHz 86Box study](../../../../docs/validation/2026-11-14-pc386-u6-u7-reference/summary.md#walk-result)
found 2.31–3.00 steps per second by median screen-scroll spacing at
the same nominal input rate. The save, input delivery, sound setting
and counting methods can affect this comparison. One ten-second
window measures responsiveness for this sequence. The game can skip
inputs, and this result cannot establish an overall CPU speed ratio.

##### Earlier motherboard model

CPU revision `67a9a3102` booted FreeDOS from FAT16 with FDXMS286 and
`DOS=HIGH`, ran `GAME.EXE`, rendered the opening battle and accepted the
[lute sequence](sim/ultima6-lute.hid) through the 8042. The character came
from the full launcher and all seven questions on the first-party CPU
using the diagnostic disk path. This run used the AT controller throughout
play. The private disk and game files are excluded from the repository.

The guest played 6, 1, 6, 1. Each row averages two notes. Gate Hz
measures bit 1 of port `61h`. Speaker Hz measures the PIT-gated output.
Both include the final disable. The timing columns give the median guest
clocks from read to write and between writes over the first 2,000 passes.
At 12 MHz, 18 clocks take 1.50 µs and 17 take 1.42 µs.

| Key | Speaker Hz | Gate Hz | Read to write | Write to write |
| --- | ---: | ---: | ---: | ---: |
| 6 | 930.20 | 931.75 | 18 | 515 |
| 1 | 555.55 | 555.06 | 17 | 521 |

Before the queued branch change, `f8e4ba635` measured 890.63 and
531.39 Hz with median write intervals of 539 and 545 clocks on the same
disk and inputs. The change to short branches in `7f240eb9a` brought both
notes within 1 Hz of the new measurements. A separate boot with logging
on RAM writes observed the game increment its counter 22,713 times and
store CAL=545, giving 22 delay iterations by integer division by 24.
The earlier snapshot had CAL=509 and 21 iterations.

These earlier speaker frequencies were 3.40% and 3.14% below the
[historical 12.5 MHz 86Box Award SCAT recording](../../../../docs/validation/2026-11-14-pc386-u6-u7-reference/summary.md#pitch-result).
Both were inside that study's ±5.9% band. This comparison uses two
short notes per key and a digital trace. The historical study used a
longer sequence and recorded audio. The [calibration study](../../../../docs/validation/2026-11-15-pc386-u6-lute-pitch-cause/summary.md)
explains why scaling the recording linearly by clock speed is unreliable.

#### Isolated port timing at 12 MHz

A local [86Box v6.0](https://github.com/86Box/86Box/tree/4fef696a4eead1d55a28d6ac0e5bd2864e5454da)
interpreter test ran the game's note routine from its first port read
through speaker disable. It used the Intel 286 row with its speed changed
to exactly 12 MHz, no FPU and an empty prefetch queue.
[The interpreter's wait setting](https://github.com/86Box/86Box/blob/4fef696a4eead1d55a28d6ac0e5bd2864e5454da/src/cpu/cpu.c#L4290-L4326)
of 1 gives two clocks per access. The row default (0) and setting 2
both give three clocks for fetch, read and write. These two settings
matched each other on every event. Starting states came from an AT run
on `89ff78134`. For key 1 the snapshot preceded a sound effect. Replaying
the native guest through that effect and one timer interrupt matched 17
port events up to the note entry. Only the loop itself was timed on
86Box. The comparison uses interpreter callbacks, without a running
motherboard, interrupts during the loop or a rendered speaker waveform.

| 86Box memory and delay count | Key | Gate Hz | Read to write | Write to write |
| --- | ---: | ---: | ---: | ---: |
| Two clocks, original count 21 | 6 | 1002.88 | 16 | 476 |
| Two clocks, original count 21 | 1 | 597.35 | 14 | 489 |
| Two clocks, calibrated count 22 | 6 | 967.12 | 16 | 494 |
| Two clocks, calibrated count 22 | 1 | 575.40 | 14 | 507 |
| Two clocks, NEAT count 17 | 6 | 1183.71 | 16 | 404 |
| Two clocks, NEAT count 17 | 1 | 703.02 | 14 | 417 |
| Three clocks, calibrated count 18 | 6 | 869.03 | 17 | 551 |
| Three clocks, calibrated count 18 | 1 | 518.47 | 14 | 560 |
| Three clocks, NEAT count 17 | 6 | 908.78 | 17 | 528 |
| Three clocks, NEAT count 17 | 1 | 541.01 | 14 | 537 |

Without interrupt overhead the interpreter ran 22,728 calibration
iterations with two-clock memory and 18,309 with three-clock memory in
a nominal BIOS tick. The game arithmetic gives 22 and 18 respectively.
Each test substitutes only the indicated count. All 8,004 values of
the low two output bits match each profile, including four disables.
The earlier AT gate rates were 3.66% and 3.54% below the count-22
interpreter results.

Replaying the same two count-22 snapshots on the native CPU with
zero-wait RAM and no interrupts isolates the I/O cost. With immediate
I/O responses the mean interval between writes is 502.00 and 502.01
clocks, compared with 500.49 and 500.53 on 86Box. Eight Tc waits on
each IN and OUT bring the means to 518.00 and 518.01 and the medians to
515 and 521. The earlier bus model used those eight waits on direct port B
transfers. No physical 12 MHz capture establishes the appropriate
waits, interrupt timing or pitch for a particular motherboard.

##### Cost of RAM, I/O and refresh

These measurements predate the sampled HOLD and count branch changes.
For the [current phase sweep](#refresh-phase-and-calibration) the
workload comes from the standalone probe. For this earlier NEAT
comparison, the same private snapshots started at the note
entry with N fixed at 17. The native CPU ran with immediate responses at
port B, then the native AT ran with the real RTL port controller, first
without PIT1 refresh and then with PIT1 in mode 2, divisor 18. The AT
test used a small reset sequence to set the chipset fields, PIT and
entry registers. There were no interrupts during the isolated loop.
Each profile matched all 2,001 gate writes per key including disable.

| Isolated 12 MHz run | Key 6 mean clocks | Key 1 mean clocks | Key 6 gate Hz | Key 1 gate Hz |
| --- | ---: | ---: | ---: | ---: |
| 86Box, two-clock RAM | 410.49 | 410.53 | 1183.71 | 703.02 |
| 86Box, three-clock RAM | 532.49 | 532.52 | 908.78 | 541.01 |
| Native CPU, zero RAM waits | 412.00 | 412.01 | 1179.27 | 700.34 |
| Native CPU, one RAM wait | 510.00 | 510.01 | 946.84 | 564.89 |
| AT, one wait, ISA ports | 533.00 | 533.01 | 907.95 | 540.41 |
| AT, one wait, ISA ports and refresh | 559.85 | 559.78 | 862.54 | 514.57 |

Each mean covers the 1,999 intervals between loop writes. One RAM wait
adds about 98 clocks per pass, ISA timing adds 23 and refresh adds about
27. With three-clock memory and the same N, the AT without refresh
and the interpreter differ by about half a clock on average. Their
individual IN-to-OUT timings still differ. The AT's lower calibrated
count offsets much of the cost of refresh in this comparison.

At zero RAM waits, with ISA and refresh and the game's own N=21,
the AT measured 533.13 clocks for both keys and gate rates of 907.77
and 540.29 Hz. That last result is an isolated gate measurement. It
does not measure the speaker output on the zero-wait machine.

A separate Ctrl+S and Y test on `df19a2afe` wrote 85 ATA sectors to a
private copy. Five files in `SAVEGAME` changed and the other 237 game
files matched. A fresh AT boot with the BIOS stack-copy correction
loaded that disk and reached the Avatar prompt. The source hash stayed
unchanged.

#### Earlier diagnostic runs

The following results predate the AL, short jump and prefetch corrections.
The matched 12 MHz runs used the same private save, no-music game files,
FreeDOS floppy, VGA BIOS and key sequence. From Iolo's inventory, press U,
Tab, Right, then Enter to select the lute. Replay keys 6 and 1 while
`Use-lute` is visible. The note window starts at the PIT channel 2 reload
of 60, and contains 2,001 port `61h` read/write pairs including the final
speaker-off write. The common pass intervals were 577 and 581 guest
clocks. The median read-to-write interval was 15 guest clocks (1.25 µs)
in both ROM versions.

With the earlier ROM, both notes gated the speaker with zero output edges.
The ROM's PIT2 setup restores the 19.885 kHz carrier. Across two repeats
per key the simulated speaker envelope measured 832.67 Hz for key 6 and
496.81 Hz for key 1. The [12.5 MHz 86Box Award SCAT capture](../../../../docs/validation/2026-11-14-pc386-u6-u7-reference/summary.md#pitch-result)
measured 962.95 Hz and 573.56 Hz. The simulated notes are 13.53% and
13.38% below those measurements. The game calibrates its delay against the
timer tick, so these frequencies are compared as observed.

The shortened U6CAL3 workload measured the calibration and delay in the
same guest after the verified DOS prompt. With zero and one RAM wait
clock, the delay-to-calibration ratios were 0.70827 and 0.69280. Median
calibrated pass costs were 582 and 579 clocks. The historical 86Box
reference ratio was 0.6217. The physical board comparison remains open.

## SPK286 speaker control

`sim-fes-pc286-speaker` retains the separate SPK286-based 12 MHz guest wrapper.

The test executes an original ROM starting at physical `FFFFF0h`, including
the far jump out of the reset alias, an odd-address word load and extra READY
waits. It checks all 6,000 iterations of a fixed delay, with the selected
scheduler's 8/4-clock taken/not-taken `LOOP` intervals after the first
iteration. The same guest drives the existing AT ISA, PIT and port B RTL.
It checks both a PIT-generated tone, on its own time base, and six edges made
by software toggling port `61h` bit 1 with the PIT gate off. The trace
`build/sim/fes-pc286/speaker.csv` under misteross records the reset and operand
bus completions, ISA strobes, instruction retirement and speaker edges on the
same clock axis. It uses no proprietary ROM, DOS image or game files.

## What must still be measured

The hardware corpus stops at an injected HLT. Its clock counts are evidence
for the covered sequences, not for warm instruction streams, real AT wait
states or elapsed time on a running 12 MHz PC. The pinned corpus has other
phase patterns for some OUT and LOOP cases. The native refill and dispatch
rules are provisional and these other patterns are open. Explicit LOCK,
general DMA arbitration, protection and remaining opcodes are also open.
The first-party core reaches a FreeDOS prompt and plays from a private
Ultima VI character save in AT simulation. The package from
[PR #321](https://github.com/fes-system/fes/pull/321#issuecomment-7680895460)
passed two cold MS-DOS 6.22 boots, divide-error frames and file persistence
on DE10 Kit A. External I/O timing remains open.

FreeDOS checks compatibility. Instruction and bus timing need longer
warm-prefetch and mixed-instruction captures. The lute comparison needs a
physical 12 MHz AT with its CPU part, clock, chipset and waits recorded.
Run identical save and key inputs and compare both port `61h` intervals and
PC speaker audio. Use emulator measurements to investigate divergences.
