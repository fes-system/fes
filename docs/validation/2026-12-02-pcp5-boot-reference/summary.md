# Pentium software boot control

The receipts name their original raw logs. Retrieve the logs and verify their hashes using the [validation archive](ARCHIVE.md).

QEMU 10.0.13 ran the two locked FES firmware images on an emulated Pentium with 16 MiB of RAM. The BIOS identified the IDE disk, executed the master boot record at physical `7C00h` and booted FreeDOS kernel build 2046 and FreeCom 0.86 to `C:\>`. An instruction-dispatch trace shows the VGA font copy, `NOT CX`, `REPNE SCASB`, operand-size-prefixed stack instructions, `JCXZ`, `RCR`, the BIOS `REP INSW` ATA data transfer, a segment-selector store and `DIV BX`. The receipt records the firmware PCs and bytes. [Input and capture digests](receipt.json)

The working PC configuration used `-machine pc,hpet=off -cpu pentium,apic=off -accel tcg -m 16 -nodefaults`. With the default interrupt configuration the BIOS waited at `F000:0869` for its tick after printing the boot-menu prompt. The successful run used the legacy PIC. Load the locked system image with `-bios "$bios"` and add `-device "VGA,romfile=$vga" -device "loader,file=$vga,addr=0xc0000,force-raw=on"`. The generic loader maps the VGA image where this BIOS scans. QMP `pmemsave` of all 32 KiB at `C0000h` matched the locked ROM before continuing the CPU. The FreeDOS control attached its locked disk with `-drive "file=$disk,format=raw,if=ide,index=0,snapshot=on"`.

For the game control, copy the pinned DOSBench disk and replace `AUTOEXEC.BAT` on that copy only, in the partition at LBA 63. Keeping the original startup batch, which redirects DOS environment output to disk, produced a DOS write error before Quake started on this QEMU machine. The replacement started the bundled CWSDPMI with `-p -s-` and launched the original Quake executable with `-nosound -nocdaudio +exec mode0.cfg +timedemo demo1`. Attach the copy with `-drive "file=$copy,format=raw,if=none,id=os" -device ide-hd,drive=os,bus=ide.0,unit=0,cyls=80,heads=16,secs=63,bios-chs-trans=none`. The original disk hash matched again after QEMU stopped.

QMP recorded paged 32-bit code running at privilege level 3. The Quake console displayed 969 frames in 10.8 seconds, 89.4 FPS, with sound disabled. This measures QEMU on the host. The DE25 performance test still requires two independent sound-on runs on the candidate FPGA package.

## P5 RTL disk boot against the Pentium oracle

From the FES root, run `python3 sources/misteross/cores/fes-pcp5/sim/bochs5.py --boot --boot-disk`. Supply `--bios PATH` to reuse a local copy of the locked system ROM and its adjacent VGA ROM. The runner selects the original FreeDOS boot disk from the pc386 fixture and verifies the kernel file against `freedos.lock`. The default `--boot` suite retains its programmed ATA cases.

Starting at reset with zeroed RAM, the P5 executes the system BIOS and VGA option ROM, reads the disk through the existing ATA controller, and runs the master boot record, FAT16 partition bootloader and early FreeDOS kernel. The probe uses the AT RTC/CMOS configuration and the performance clock profile's RTC and ATA reset rates. The guest sees the controller's actual register and data responses. The Bochs Pentium CPU independently executes each retired instruction with a separate RAM image and the observed controller reads. The harness checks the next PC, CS, CR0, all eight general registers, defined flags, port transactions and CPU writes at retirement. The separate whole-motherboard simulation covers external PIC delivery.

| Guest hand-off | Matched retirements | Data verified in both guest RAM images |
| --- | ---: | --- |
| Master boot record at physical 7C00h | 4,211,686 | All 512 bytes of disk LBA 0 |
| Partition boot record at physical 7C00h | 4,213,332 | All 512 bytes of disk LBA 63 |
| FreeDOS `KERNEL.SYS` at 0060:0000 | 4,511,897 | All 68,386 bytes of the file extracted independently from FAT16 |
| Relocated kernel at 8FD3:997D | 4,512,754 | 857 further matched retirements following the kernel entry |

The ATA controller read 237 sectors across 15,168 eight-byte transfers. The backing rejects writes and out-of-range requests. Both boot sectors and the kernel reached RAM through guest instructions. The run ends at the transfer to the relocated kernel. FreeDOS command execution, DPMI and Quake on the P5 remain separate milestones. [RTL, media, oracle and per-sector receipt](ata-kernel.json)

## FreeDOS kernel banner at the bring-up clock

At `64dd21ffb6`, the full P5 motherboard ran with a 61.437908 MHz machine clock and the locked FreeDOS disk. Verilator 5.054 reached the build-2046 kernel banner in VGA text memory. After 4,647,496 retirements, execution stopped at the unsupported `RET 2` at `8FD3:C717`. The simulation recorded 22 displayed frames, with zero capture drops or underflows at scanout, presentation and the video plane. The simulator returns exit 1 at this instruction boundary. FreeCOM has yet to start. [Whole-board simulation receipt](bringup-banner.json)

## Ring-0 DPMI reference

The DOSBench distribution includes `CWSDPR0.EXE`. On a private copy of the disk, it ran the original Quake executable under QEMU Pentium and completed 969 frames in 10.1 seconds after a console-issued `timedemo demo1`. The console confirmed 320×200 mode and selected Sound Blaster DMA channel 1. The QEMU audio capture contained zero samples. The result is a software reference.

The game ran at CPL 0 with `CR0.PG=1`, `CR4.PSE=1`, and LDT-based CS, DS and SS at linear base `0x10000000`. FS and GS had base zero. This confirms that the ring-0 DPMI path still requires actual paging and segment bases. [Configuration and readback](ring0-reference.json)

## Stock DOSBench and its standard extender

The lean P5 motherboard simulation booted the untouched DOSBench disk through its Games menu and FreeCOM prompt. Managed keyboard input installed its bundled CWSDPMI r1 and launched its original Quake executable. At 61.437908 MHz, revision `4402e241f9` reached the Quake loader's protected CPL3 copy at `0087:03D8` after 20,685,972 retired instructions. A page walk from the simulated CR3 identified all 16 instruction bytes in the original executable. [P5 execution and raw capture](original-dosbench-user-rep.json)

On the separate native reference disk, the first destination write from that instruction faults on linear `10001000h` with page-fault error 6. The native Quake client later takes #NM on its first `FNINIT` at `00A7:5256C`. Both exceptions switch to the ring-0 stack from the current TSS. The RTL differential fixture on `72002aee79` matches the original Pentium through page mapping and REP retry, the bounded x87 fault and retry, and repair of a faulting outer IRETD. The stock motherboard timedemo remains unmeasured. [Native registers and instructions](standard-cwsdpmi-transition-reference.json) · [RTL oracle inputs and results](protected-supervisor-stack-oracle.json)
