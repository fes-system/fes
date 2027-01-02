# FES pc386 machine

The AT-class 386 PC of the [pc386 machine design](../../docs/pc386-machine-design.md),
built around [`fes_i386_cpu`](../fes-common/rtl/i386/). This directory holds
phases M1 to M5: the AT core, the firmware build, the register-level VGA with
its capture writer, the 720p presenter, the display plane on DDR port 2, and a
simulation of the machine with the Bochs oracle standing in for the CPU. The
speaker, OPL2, Sound Blaster 16 DSP (4.05), CT1745 mixer and stereo L/R mixer are checked beside the AT core.
Phase M5 (CPU Phase 3) is the [system](#m5-system): the machine with
`fes_i386_cpu` on DDR port 0 in a DE10-Nano package, `fes.pc386`, sealed with
Quartus 17.0.2.

## Layout

| Path | Content |
| --- | --- |
| [`rtl/pc386_at_core.sv`](rtl/pc386_at_core.sv) | The AT core: every on-board device behind the CPU's I/O, INTA, A20M, reset, FLUSH and DMA ports |
| [`rtl/pc386_io.sv`](rtl/pc386_io.sv) | I/O decoder: AT bus sizing and the `isa8`, `isa16` and `vga` timing classes |
| [`rtl/pc386_pic.sv`](rtl/pc386_pic.sv) | Two [KF8259](../fes-common/vendor/kf8259/README.md) in cascade, the slave on master IR2 |
| [`rtl/pc386_sysctl.sv`](rtl/pc386_sysctl.sv) | Ports 61h, 92h and 80h |
| [`rtl/pc386_kbc.sv`](rtl/pc386_kbc.sv) | 8042, PS/2 keyboard and PS/2 aux mouse; the host's keys (`pc386_key_events`): `fes.keyboard.events` presses and releases to set 2 makes and breaks, typematic repeat |
| [`rtl/pc386_rtc.sv`](rtl/pc386_rtc.sv) | MC146818A clock with 128 bytes of CMOS and the configuration bytes |
| [`rtl/pc386_ata.sv`](rtl/pc386_ata.sv) | ATA disk with a two-sector buffer on a 64-bit image port, the dirty map and the save fence |
| [`rtl/pc386_gameport.sv`](rtl/pc386_gameport.sv) | IBM PC Gameport (`200h–207h`), two 2-axis sticks or 4-button pad driven by `fes.gamepad.ports` |
| [`rtl/pc386_uart.sv`](rtl/pc386_uart.sv) | NS16550A COM1 UART (`3F8h–3FFh`, IRQ 4) with logic-only 16-byte FIFOs and loopback |
| [`rtl/pc386_mpu401.sv`](rtl/pc386_mpu401.sv) | MPU-401 MIDI controller (UART mode, `330h–331h`, IRQ 2/9) with MLAB-backed 16-byte TX/RX FIFOs |
| [`rtl/pc386_mpu401_bridge.sv`](rtl/pc386_mpu401_bridge.sv) | HPS DDR bridge for MPU-401 MIDI TX/RX byte rings and 48 kHz stereo PCM audio return (`0x02500000`, 2 M10Ks) |
| [`rtl/pc386_rate.sv`](rtl/pc386_rate.sv) | Rational clock enable for every guest time base |
| [`rtl/pc386_vga.sv`](rtl/pc386_vga.sv) | VGA registers, the port and MMIO FIFO, planar read and write logic, the write coalescer, the port 1 arbiter |
| [`rtl/pc386_vga_scanout.sv`](rtl/pc386_vga_scanout.sv) | CRTC raster at the guest dot clock, line prefetch, attribute controller, DAC, capture writer |
| [`rtl/pc386_presenter.sv`](rtl/pc386_presenter.sv) | Area-weighted scaling of the newest capture to 960 x 720 in the 720p raster |
| [`rtl/pc386_plane_bridge.sv`](rtl/pc386_plane_bridge.sv) | The display plane's reads on port 2: clock crossing, 128-to-64-bit beats, the plane's port guard |
| [`rtl/pc386_ems.sv`](rtl/pc386_ems.sv) | The [EMS board](../../docs/pc386-machine-design.md#ems-board): four write-only page registers (260h-263h), and the E0000h frame's CPU accesses and 8237 cycles as single beats into board memory at window offset 20 MiB on port 2 |
| [`rtl/pc386_port2.sv`](rtl/pc386_port2.sv) | DDR port 2 arbiter: plane, presenter, capture, the EMS board, then the shell's reads and single-beat writes |
| [`rtl/pc386_machine.sv`](rtl/pc386_machine.sv) | The machine without the CPU: AT core, VGA, EMS board, presenter, port 2, display plane |
| [`rtl/pc386_ram.sv`](rtl/pc386_ram.sv) | Inferred RAMs and FIFOs: one clock, two clocks, show-ahead |
| [`rtl/pc386_audio.sv`](rtl/pc386_audio.sv) | Audio beside the AT core: the OPL2 and DSP on its sound port, IRQ routing, the mixer |
| [`rtl/pc386_opl2.sv`](rtl/pc386_opl2.sv) | OPL2: the [opl2_fpga import](vendor/opl2_fpga/README.md) behind the AdLib port, with status, timers and the 49,715.9 Hz enable |
| [`rtl/pc386_sb.sv`](rtl/pc386_sb.sv) | Sound Blaster 16 DSP (version 4.05) and CT1745 mixer: SB 2.01 / ADPCM backwards compatibility, 8-bit ch1 and 16-bit ch5 DMA, split 8/16-bit IRQ acks |
| [`rtl/pc386_mixer.sv`](rtl/pc386_mixer.sv) | Stereo L/R 48 kHz box-filter resampler for speaker, OPL2 and SB16 DSP with zero-DSP CT1745 attenuation, DC blocker and unity-exact mono downmix for DE25 |
| [`rtl/top.sv`](rtl/top.sv) | The board shell: PLLs, the HPS GP interface, HDMI I2C, `fes_hps_ddr`, 720p HDMI and I2S |
| [`rtl/pc386_system.sv`](rtl/pc386_system.sv) | The `fes.computer` 1.1 mailbox and [storage endpoint](../fes-common/rtl/fes_computer_storage.v), the machine, its audio and `fes_i386_cpu`: Hold and the DDR ports' hold, the record's settings, the CPU's resets, I/O and INTA handshake, attribute map, the status words |
| [`rtl/pc386_rom.sv`](rtl/pc386_rom.sv) | The BIOS and VGA BIOS in M10K, answering the CPU's port 0 reads of their ranges |
| [`rtl/pc386_disk.sv`](rtl/pc386_disk.sv) | The ATA image at window offset 128 MiB on port 2: the drive's image port and Commit's CRC pass |
| [`rtl/pc386_status.sv`](rtl/pc386_status.sv) | The status ring at window offset 16 MiB on port 2, in front of the disk, when built with `STATUS_RING` (off by default): the status words every 2^16 clocks, which the HPS reads with [`pc386_cpu_status.py`](../../scripts/pc386_cpu_status.py) |
| [`rtl/pc386_snapshot.sv`](rtl/pc386_snapshot.sv) | Carries the presenter's and the plane's pixel-clock counters whole into the system clock |
| [`rtl/pc386_system_pll.v`](rtl/pc386_system_pll.v) | The sealed system clock and the 12.288 MHz audio clock |
| [`constraints-oss.qsf`](constraints-oss.qsf), [`toolchain.lock`](toolchain.lock) | Pins (both lanes), and the core's lock (the i386 lock's nextpnr and Mistral, Yosys main) |
| [`clocks.sdc`](clocks.sdc) | The Quartus lane's clocks |
| [`vendor/opl2_fpga/`](vendor/opl2_fpga/README.md) | The YM3812 import (LGPL-3.0), with the local changes that make it sample-exact |
| [`vendor/nuked-opl3/`](vendor/nuked-opl3/README.md) | Nuked-OPL3 (LGPL-2.1), the OPL2 reference in simulation only |
| [`firmware/`](firmware/) | Bochs ROM BIOS and LGPL VGABios sources, `source.json` manifests, `firmware.lock` |
| [`sim/machine_tb.cpp`](sim/machine_tb.cpp) | `pc386_machine` with the Bochs oracle as CPU, guest memory and DDR models; records VGA traces and frames. `--cpu rtl` runs `fes_i386_cpu` instead |
| [`sim/system_tb.cpp`](sim/system_tb.cpp) | `pc386_system` with all three DDR ports on one window model, and a host that launches and stops it as libmister-runtime does, through the mailbox and the window |
| [`sim/rtl_stop_test.asm`](sim/rtl_stop_test.asm) | The stop test disk for `--cpu rtl`: what the RTL still stops on (#1721), LOADALL in real mode and a far JMP through a call gate in protected mode and under paging from an aliased linear address (#1722), whose bytes the bench reads through the page tables; also compares full-AX SMSW and the LAHF flags byte after BIOS and checks SMSW after a CR0 write (#1748) |
| [`sim/devices_tb.cpp`](sim/devices_tb.cpp) | Directed checks of the AT core through its I/O port |
| [`sim/fdc_reference.cpp`](sim/fdc_reference.cpp), [`sim/fdc_replay_tb.cpp`](sim/fdc_replay_tb.cpp), [`sim/fdc_divergences.toml`](sim/fdc_divergences.toml) | `pc386_fdc` against Bochs's `iodev/floppy.cc`, case by case, with every recorded difference (`fdc` suite) |
| [`sim/floppy_test.asm`](sim/floppy_test.asm) | FLOPTEST.COM, the `floppy` suite's check of the drives, the CMOS configuration and the BIOS change line across four swaps |
| [`sim/ems_tb.cpp`](sim/ems_tb.cpp) | The EMS board alone on the port 2 model: directed cases, DMA cycles and a random run against a reference board (`benches` suite) |
| [`sim/fesems.asm`](sim/fesems.asm) | FESEMS.SYS, the EMS board's LIM 4.0 driver ([EMS driver](#ems-driver)) |
| [`sim/ems_test.asm`](sim/ems_test.asm) | EMSTEST.COM, the `ems` suite's check of the board and driver through INT 67h on boot menu entry 3 |
| [`sim/keyboard_tb.cpp`](sim/keyboard_tb.cpp), [`sim/key_events_host.h`](sim/key_events_host.h) | The 8042 alone with the bench as the host of `fes.keyboard.events`: every usage, the order of a difference, refused and dropped events, typematic timing |
| [`sim/key_port_tb.cpp`](sim/key_port_tb.cpp), [`sim/key_port_top.sv`](sim/key_port_top.sv) | The same through the GP mailbox: what it refuses, and the status word |
| [`sim/hid_set2_reference.py`](sim/hid_set2_reference.py), [`sim/hid_set2_reference.h`](sim/hid_set2_reference.h) | The keyboard bench's expected bytes, derived from a Linux tree's HID and AT keyboard tables |
| [`sim/input_test.asm`](sim/input_test.asm) | INPUT.COM, the system suite's keyboard and mouse exercise through INT 15h C2xx and INT 16h |
| [`sim/audio_tb.cpp`](sim/audio_tb.cpp) | Directed checks of the DSP, the OPL2's AdLib port and the mixer, through the AT core |
| [`sim/opl2_tb.cpp`](sim/opl2_tb.cpp) | The OPL2 against Nuked-OPL3, sample for sample, on random programs and captured port logs |
| [`sim/audio_link.h`](sim/audio_link.h), [`sim/opl2_reference.h`](sim/opl2_reference.h) | The AT core and audio models joined as wires; the Nuked-OPL3 stepper |
| [`sim/sound.asm`](sim/sound.asm) | SOUND.COM, the start-up exercise the sound suite runs at the FreeDOS prompt |
| [`sim/fixtures/`](sim/fixtures/) | The OPL2 port writes the sound suite captured, replayed by the opl2 suite |
| [`sim/vga_replay_tb.cpp`](sim/vga_replay_tb.cpp), [`sim/vga_replay_top.sv`](sim/vga_replay_top.sv) | Replays a VGA trace into the RTL VGA and Bochs's VGA and compares reads, VRAM and frames |
| [`sim/vga_reference.cpp`](sim/vga_reference.cpp), [`sim/vga_reference.h`](sim/vga_reference.h) | The reference: Bochs's `vgacore.cc` and GUI renderer behind a small interface |
| [`sim/vga_divergences.toml`](sim/vga_divergences.toml) | Every Bochs-versus-RTL VGA divergence with its deciding case |
| [`sim/vga_test.asm`](sim/vga_test.asm) | The VGA test disk: VGA BIOS text, mode 13h, mode Y, mode 12h |
| [`sim/presenter_tb.cpp`](sim/presenter_tb.cpp), [`sim/pc386_presenter_model.h`](sim/pc386_presenter_model.h) | The presenter against its bit-exact C++ model |
| [`sim/capture_tb.cpp`](sim/capture_tb.cpp), [`sim/vga_capture_top.sv`](sim/vga_capture_top.sv) | Forces capture FIFO overflow and checks that the damaged frame is discarded and a later frame completes |
| [`sim/plane_tb.cpp`](sim/plane_tb.cpp), [`sim/plane_top.sv`](sim/plane_top.sv) | The plane through the bridge and the port 2 arbiter beside the presenter and capture traffic |
| [`pc386_ddr_model.h`](../fes-common/sim/i386/pc386_ddr_model.h) | The DDR window and 64-bit port model with the measured latency |
| [`sim/freedos.lock`](sim/freedos.lock) | The FreeDOS kernel 2046 source archive and how its kernel and SHARE are built (toolchains, patches, output hashes), the FreeDOS 1.4 package commits and the file hashes of the simulation and games disks |
| [`sim/freedos-patches/`](sim/freedos-patches) | Our patches to FreeDOS source, each with its upstream report: the kernel's 10A6h stub (#1777, FDOS/kernel#276), and a fixed build date so the kernel build reproduces |
| [`sim/share_test.asm`](sim/share_test.asm) | `SHRTEST.COM`: delete and rename under SHARE on the games image's entry 4 (`--suite share`, #1777) |
| [`sim/fesenv.asm`](sim/fesenv.asm) | FESENV.COM: the games disk's `BLASTER` line from CMOS 60h-62h |
| [`sim/mousedef.asm`](sim/mousedef.asm) | MOUSEDEF.COM: the games disk's default CuteMouse event handler, run after `LH CTMOUSE` |
| [`sim/game-drives.toml`](sim/game-drives.toml) | The game drives' titles: source zips and their SHA-256, folders, launch commands and keys |

The 8254 is the shared KF8253 with `READ_BACK = 1`. Both DMA controllers use
the shared [`fes_dma8237.sv`](../fes-common/rtl/fes_dma8237.sv) with AT
parameters; controller 2 runs `WORD_ADDRESS = 1` for 16-bit transfers on
channel 5 (used by SB16). Audio uses Sound Blaster 16 DSP 4.05 + CT1745 mixer
with true L/R stereo HDMI I2S output on DE10.

## Running

The simulation accepts the system Verilator or an explicitly selected binary
through `--verilator` (or `VERILATOR`). Verilator 5.054 and newer use the
pc386-specific lint controls for intentional FPGA power-on initializers and
the imported OPL2; the controls are not passed to older tools that do not
recognize `PROCASSINIT`. The runner does not select the toolchain lock itself.

```sh
python3 scripts/build_pc386_firmware.py --download     # dev86, then both ROMs, checked against the lock
python3 scripts/build_pc386_freedos_image.py --download  # the FreeDOS fixture in build/
python3 scripts/build_pc386_freedos_image.py --profile games --download  # the games image (HIMEMX, UMBM, CuteMouse, MOUSEDEF, MEM, BLASTER)
python3 scripts/build_pc386_game_drive.py --download real  # a game drive: the games image plus user-supplied titles, in ~/fes-drives/pc386
python3 scripts/sim_fes_pc386.py --suite devices        # directed device checks, about 10 s
python3 scripts/sim_fes_pc386.py --suite storage        # the fes.computer 1.1 golden exchanges, about 2 min
python3 scripts/sim_fes_pc386.py --suite audio          # DSP, OPL2 timers, mixer, about 1 min
python3 scripts/sim_fes_pc386.py --suite opl2           # OPL2 against Nuked-OPL3, about 30 s
python3 scripts/sim_fes_pc386.py --suite benches        # presenter, capture overflow recovery, display plane and EMS board on port 2
python3 scripts/sim_fes_pc386.py --suite boot --download  # BIOS POST to the FreeDOS prompt and its VGA replay
python3 scripts/sim_fes_pc386.py --suite boot --cpu rtl   # the RTL must reach the prompt without stops, stalls or oracle steps
python3 scripts/sim_fes_pc386.py --suite boot --image games --cpu rtl --type 'mem|' --expect 'high memory area'  # the games image
python3 scripts/sim_fes_pc386.py --suite boot --image games --type 'set|' --expect 'BLASTER=A220 I7 D1 H5 T6'  # FESENV from CMOS
python3 scripts/sim_fes_pc386.py --suite rtl-stops        # the RTL's stop path on the stop test disk, against the oracle
python3 scripts/sim_fes_pc386.py --suite fdc --download    # pc386_fdc against Bochs's floppy controller, case by case
python3 scripts/sim_fes_pc386.py --suite floppy --download     # FLOPTEST.COM: the drives, their CMOS bytes and the BIOS change line across four swaps
python3 scripts/sim_fes_pc386.py --suite floppy --cpu rtl      # the same from the prompt on fes_i386_cpu
python3 scripts/sim_fes_pc386.py --suite floppy-boot --download  # boot the FreeDOS floppy in A: with the launch's boot device set to A:
python3 scripts/sim_fes_pc386.py --suite a20 --download   # A20TEST.COM: A20 off at boot, INT 15h 24xx/87h, a shutdown resume, HIMEMX's method and XMS 03h-06h
python3 scripts/sim_fes_pc386.py --suite c2xx --download  # C2TEST.COM: INT 15h C205h with key and aux bytes at the 8042, and while keys are typed
python3 scripts/sim_fes_pc386.py --suite ems --download   # EMSTEST.COM on boot menu entry 3: the EMS board through FESEMS.SYS's INT 67h
python3 scripts/sim_fes_pc386.py --suite ems --cpu rtl    # the same with fes_i386_cpu from the prompt (the oracle boots)
python3 scripts/sim_fes_pc386.py --suite wait --download  # WAITTEST.COM: INT 15h AH=86h waits from 0 us to 300 ms return in their time
python3 scripts/sim_fes_pc386.py --suite speaker --download  # SPKTEST.COM: PIT counter 2 in mode 3 from POST; a count-only write gives the speaker carrier
python3 scripts/sim_fes_pc386.py --suite cpu-profile --download  # CPUPROF.COM on the oracle, then a 20 ms machine_tb --cpu-profile window on the RTL
python3 scripts/sim_fes_pc386.py --suite sound --download  # boot, then SOUND.COM; writes sound.wav
python3 scripts/sim_fes_pc386.py --suite vga              # presenter, capture and plane benches, VGA test disk, replay
python3 scripts/sim_fes_pc386.py --suite wfw --cpu rtl    # WfW 3.11 from the DOS prompt to Program Manager on the RTL; 1-2 hours, periodic (skips without the drive)
python3 scripts/synth_fes_pc386.py --cache-root /abs/out/cache/misteross-toolchains  # machine-only synthesis
python3 scripts/sim_fes_pc386.py --suite system         # M5: FreeDOS to the prompt on pc386_system, about an hour
make toolchain-fes-pc386 CACHE_ROOT=/abs/out/cache/misteross-toolchains GPU_ROUTER=HIP  # or CUDA, or OFF on CPU-only hosts (once per lock)
python3 cores/fes-pc386/tools/build_pc386_product.py --with-lockstep --cache-root /abs/out/cache/misteross-toolchains  # firmware, fresh full lockstep, then the Quartus 17.0.2 seal (--seed; optional --gpu-router HIP|CUDA|OFF)
```

The boot suite runs the locked BIOS and VGA BIOS on `pc386_machine`, boots the
FreeDOS disk, types `dir` at the prompt and requires its listing in VRAM, then
checks that every CPU I/O completed at its class time and replays the boot's
VGA trace against Bochs's VGA. The vga suite runs the presenter and port 2
benches, boots the VGA test disk, compares each marked picture's 720p frame
(presenter and closed plane) with the presenter model, and replays that trace.
Each writes `build/sim/fes-pc386/<suite>/report.json` (POST codes, debug-port
text, I/O histogram, final screen, frames, replay counts) and logs; the vga
suite writes the marked captures and 720p frames as PPM files in `frames/`.
The boot takes about 7 minutes of wall time and its replay one more; the vga
suite about 6 minutes in all. `PC386_TRACE_IO=1` makes `machine_tb` print every I/O but port
80h.

### CPU profile

`machine_tb --cpu rtl --cpu-profile F` sorts every system clock that
`fes_i386_cpu` runs into one cause, and each retirement's clocks into its
instruction class ([`sim/cpu_profile.h`](sim/cpu_profile.h)), for CPU Phase 4
([design](../../docs/i386-cpu-design.md#phase-4-speed)). It reads the CPU's
D-stage issue and wait terms through
[`sim/cpu_profile.vlt`](sim/cpu_profile.vlt) (`public_flat_rd`), so the RTL is
unchanged. `--rtl-from S` and `--rtl-at-flip N` run the oracle from reset and
hand its state to the RTL at that simulated time and page flip (a write to CRTC
register 0Ch), with cold caches; `--rtl-for S` ends the run S seconds later.
The bench appends a snapshot of the counters at the handover, every
`--cpu-profile-every` seconds and at the end, and
`scripts/pc386_cpu_profile.py F --from A --to B` reports the window between two
snapshots:
- **Causes.** Clocks by cause:
  - issued uops;
  - redirect refill;
  - fetch and L1I;
  - L1D and port 0;
  - microcode;
  - the AGI, store-to-load, flags, ESP and segment interlocks;
  - multiply and divide;
  - I/O, MMIO, and a store buffer full behind VGA writes;
  - halt.
- **Window counters.** The summary reports commits, in-flight uops at both
  window boundaries and sampled flush cycles separately. A selected window
  can split a uop's lifetime, so its issue and commit deltas cannot identify
  which issued uops were flushed. Flush cycles include non-branch flushes and
  are not an attribution of wrong-path uops.
- **Redirects.** The clocks from each taken branch to its target's
  retirement, by branch class.
- **Classes and sites.** The instruction classes, and the hottest sites
  summed over the window.

A data load never holds D, since it is at M1-M2 ahead of the
ALU, so a load's result into an address (AGI) is the only load-use interlock.
The bench runs about 12 wall minutes per simulated second on the RTL.

```sh
build/sim/fes-pc386/machine/obj/Vpc386_machine --bios build/firmware/pc386/pc386-bios.bin \
  --vgabios build/firmware/pc386/pc386-vgabios.bin --disk doom.img --cpu rtl --type 'doom -timedemo demo3|' \
  --rtl-at-flip 40 --rtl-for 10 --cpu-profile cpu.prof
python3 scripts/pc386_cpu_profile.py cpu.prof --from 22.7 --to 32.3 --json window.json
```

The cpu-profile suite is the short window: CPUPROF.COM
([`sim/cpu_profile_test.asm`](sim/cpu_profile_test.asm)), typed at the FreeDOS
prompt, runs a little of every cause each frame; the RTL takes over at its
fourth page flip for 20 ms, and the suite requires every clock sorted, no
stops, and taken branches and clocks in each cause the program exercises.

`make sim-fes-pc386` runs the directed device, audio and OPL2 checks plus the
presenter, capture and display-plane benches. The sound suite boots the same
FreeDOS fixture, runs SOUND.COM, checks the OPL2 samples against Nuked-OPL3,
and checks the speaker and DSP tones in the 48 kHz output. It writes
`build/sim/fes-pc386/sound/sound.wav`, section measurements and the captured
OPL2 port log. The game suite boots a prebuilt game drive
([game drives](../../docs/pc386-game-drives.md)), starts a title and reports
its audio activity and the RTL's stops; the user-supplied game files stay
outside the repository.

## Simulation model

- **CPU.** The Bochs level-3 oracle of the [i386 Phase 0 adapter](../fes-common/sim/i386/README.md).
  Each retired instruction advances the RTL four system clocks
  (`--cycles-per-instruction`; about a 25 MIPS CPU at 100 MHz). Nothing in the
  boot calibrates against it; it sets how long the boot takes. IN, OUT and INTA
  run through the RTL inside the instruction and take its device time on top.
  A halted CPU lets the RTL run until INTR.
- **RTL CPU (`--cpu rtl`).** [`fes_i386_cpu`](../fes-common/rtl/i386/) on the
  system clock with its L1I, L1D and bus interface: guest memory through HPS
  DDR port 0 (`Port0` below), the machine's MMIO, DMA and FLUSH ports wired to
  its own, its I/O and INTA ports on the AT core, INTR from the PICs, and
  A20M. Its attribute map is the machine's: A0000h-BFFFFh MMIO, the VGA and
  system BIOS ranges read-only, upper RAM on, 16 MiB of RAM. The CPU posts VGA
  stores in order as they retire and reads VGA memory only for the oldest uop,
  so never on a wrong path; an I/O access waits until its write buffer is
  empty. An encoding the CPU has not built stops it: the bench holds the CPU
  in reset until its write buffer has drained, runs that instruction on the
  oracle from the RTL's state, keeps the oracle running through protected
  mode and V86 (serving DMA and FLUSH itself meanwhile), and restarts the RTL
  from the oracle's state. The boot suite's `boot-rtl/report.json` lists the
  stops by stem, with the lockstep's scope. For `--suite boot --cpu rtl`, any
  stop, stall or oracle step fails the run: the RTL itself must reach the
  prompt. While the CPU waits for an I/O cycle or sits in HLT with nothing in
  flight, only the machine is clocked.
- **Memory.** 16 MiB of host pages: the ROMs at F0000h (aliased at FFFF0000h)
  and C0000h are read-only, C8000h-EFFFFh is RAM. With `--cpu rtl` these
  pages are what port 0 serves at window offset 4000000h plus the physical
  address, the ROM images in the two ROM ranges. A0000h-BFFFFh is MMIO into
  the RTL VGA: each access becomes dword requests with byte enables in address
  order, writes posted, reads blocking. Above 16 MiB is a hole.
- **DDR.** Ports 1 and 2 are `pc386_ddr_model.h` ports on one 256 MiB
  window: reads answer 17-18 clocks after the command, 32-51 for 1.5% and
  54-79 for 0.1% (Kit B, archive DeanoC/fes#1076),
  commands are refused at random and while 14 reads wait, all from a seeded
  generator so a replay sees the same timing. The screen text is read from
  VRAM in the window. With `--cpu rtl`, port 0 is the 128-bit `Port0`, with
  Kit A's port 0 timing: 18-19 clocks for most reads, 47-51 for the slowest
  1%, and a tail to 135.
- **Pixel clock.** 74.25 MHz, interleaved with the system clock in time. It
  runs only while a marked picture waits for its 720p frames (or from
  `--pixel-from`), so the presenter and plane cost nothing otherwise.
- **Disk.** The image file behind the ATA device's 64-bit image port, answered
  in the next clock. The geometry is inferred from the first partition entry's
  end CHS, as FogCast will.
- **Clock.** 100 MHz; every guest rate is a rational enable of it.

## Audio

[`pc386_audio`](rtl/pc386_audio.sv) sits beside the AT core, as the design's
block diagram has it: the AT core decodes the Sound Blaster's base range and
388h-389h onto a sound port (isa8 cycles), takes DREQ1 into its 8237 and the
DSP's IRQ into its PICs, and hands out the speaker level. The benches Verilate
the two as separate models and join them in [`audio_link.h`](sim/audio_link.h)
as wires would; the machine top level will instantiate both.

- **OPL2.** Sample-exact against Nuked-OPL3's default build in OPL2 mode; the
  [import README](vendor/opl2_fpga/README.md) lists the local changes. Register
  writes reach the import only between samples (it computes for 72 clocks of
  each 2,011); one that arrives meanwhile waits in a four-entry queue. Timer 1
  counts every 4 samples (80.5 us) and timer 2 every 16 (321.8 us). Status
  reads {IRQ, T1, T2, 00110b}; the data port reads FFh. Register 01h bit 5 and
  CSM mode are not modelled, as in Nuked-OPL3.
- **DSP.** The commands and behaviour of the
  [design's table](../../docs/pc386-machine-design.md#sound-blaster-20-dsp),
  plus 80h, E4h and E8h. Reset completes 20 us after release; F2h's IRQ comes
  10 us after the command; the status ports read AAh and 2Ah; odd ports alias
  the even one below. The DSP's settings after reset: time constant D3h
  (22.2 kHz), block size 2048, speaker off.
- **Mixer.** OPL2 and DSP at half scale, speaker at 16384 when on, integrated
  per 48 kHz period at system-clock resolution and divided by the period's
  length, then a DC blocker near 30 Hz and saturation. The benches make the
  48 kHz request from a rational enable; the shell will take it from the I2S
  output's frame request.
- **Reset.** The import's registers and register memories start at their
  declared initial values; only the machine reset (a launch)
  restarts the audio, as the AdLib's IC pin did. A CPU reset does not.

## Recorded behaviour and deviations

- **CMOS.** Besides the bytes the design lists, the machine writes what the
  Bochs emulator writes and this BIOS reads: 14h (VGA, the PS/2 port, the x87
  and the floppy drives as fitted), the fixed-disk geometry at 1Bh-23h (the
  BIOS copies it into the INT 41h table) and 3Fh bit 0 (no F12 boot menu,
  which would wait three seconds for a key). The floppy drive types (10h and
  14h) and the launch's boot device (2Dh, 38h and 3Dh) are inputs of
  `pc386_system`, no drives and a hard-disk launch until slice F3 of
  [removable media](../../../../docs/design/pc386-removable-media.md) reads them
  from the `fes.pc386.machine` record.
- **ATA writes complete into the buffer.** The Bochs BIOS reads status right
  after its `outsw` and requires DRDY with BSY clear, so a sector is reported
  done once it is whole in the buffer; the store to the image follows, and the
  next command waits for it. A torn sector still never reaches the image.
- **READ MULTIPLE prefetch.** The next sector is fetched while the guest reads
  the current one. The image port must deliver a sector (64 beats) faster than
  the guest reads one (92 us at `isa16`); a slower port would make a block read
  return stale data. The simulation's port answers in a clock.
- **Absent slave.** With DEV set, status reads 00h and the other registers are
  shared, as in Bochs's drive model. The BIOS then lists "ata0 slave: Unknown
  device" and logs one "IDE time out" while waiting for BSY after SRST.
- **KF8259 INT.** The import holds INT once raised until it is acknowledged, so
  a request that is masked before INTA is taken as a spurious IR7.
- **Keyboard input** is `fes.keyboard.events`' presses and releases, through the
  [keyboard model](../../docs/pc386-machine-design.md#keyboard-model) inside
  the 8042; its deviations are recorded there. The aux mouse takes a packet
  once the machine is out of reset.

## VGA

- **Ports and FIFO.** VGA port writes and MMIO writes share a 16-entry FIFO
  and are processed in order; a port write completes in four clocks (a clock
  later than the M1 stand-in, as the byte is posted through a register), and
  a byte waits while the FIFO is full. The machine bench reports those waits
  apart from the class time (`IOWAIT`). A port read waits until the FIFO has
  drained. An MMIO read also drains the
  write coalescer first.
- **Planar logic.** One VRAM word write per clock: the bytes of a dword that
  share a planar offset (a chain-4 dword, an odd/even pair) go together, each
  plane taking its own byte. Chain-4 is plane A[1:0] at A >> 2; odd/even is
  planes A[0] ? 1,3 : 0,2 at A with bit 0 cleared, as Bochs and the CRTC's
  word mode (C << 1) have it. Reads use the sequencer's chain-4 and odd/even
  bits for both directions, as Bochs does.
- **Coalescer.** Four 32-byte lines in allocation order; a line drains when a
  write needs its place, before any MMIO read, or after 64 idle clocks.
- **Scanout.** Line N + 1 is fetched during line N, one single-beat read per
  character column (two per column in text mode, the font byte read as each
  character arrives), at most 12 outstanding. The start address, preset row
  scan and byte panning latch at the start of vertical retrace; pixel panning
  at each line start. Doubleword and byte mode address VRAM at C, word mode at
  C << 1 with bit 0 from C[13] or C[15]. The system clock must be at least
  twice the dot clock.
- **Capture.** Up to 800 x 600 pixels a frame, every scan line (mode 13h is
  captured as 320 x 400), 256-colour modes at half the dot rate, into three
  2 MiB buffers on port 2. A beat-FIFO or line-descriptor overflow invalidates
  the in-progress frame; the writer drains before a capture buffer is reused.
  The overscan border is not captured.
- **Presenter.** The newest complete capture at each 720p frame, scaled to
  960 x 720 by the area-weighted filter in the RTL's header; DSP use is nine
  9 x 9 multipliers for the blends and two 27 x 27 for the weights.
- **Divergences from Bochs's VGA** are listed in
  [`sim/vga_divergences.toml`](sim/vga_divergences.toml), including current
  M2 limitations against IBM VGA behavior.
- **Not built:** the vertical retrace interrupt (CRTC 11h bits 4-5), graphics
  blink (attribute bit 3 in graphics modes), cursor skew, display enable skew,
  9-dot 256-colour modes.

### Native capture on DE10

The DE10 pc386 producer publishes capture metadata for its existing VGA buffers
and a separate 48 kHz mono PCM ring. These are diagnostic interfaces for a
running, leased pc386 session. The native capture excludes the VGA overscan
border, the 720p scaler and the launcher overlay. The FPGA keeps driving HDMI
through the local presenter and mixer while the HPS reads the native streams.

Use the FES DE10 SDK to build the standalone reader from the repository root.
Run the reader as a temporary diagnostic binary under the kit's existing lease,
after loading the matching package through the agent. Its read-only noncached
mapping covers the reserved capture ranges. Remove the diagnostic binary and
stop the session before releasing the kit.

```sh
"$DE10_SDK/bin/arm-linux-gcc" -std=c11 -O2 -static -pthread \
  scripts/pc386_native_capture_reader.c -o pc386_native_capture_reader

python3 scripts/pc386_native_capture.py screenshot vga.png \
  --source ssh KIT /tmp/pc386_native_capture_reader --single

python3 scripts/pc386_native_capture.py record game.mkv --fps 70 --audio \
  --source ssh KIT /tmp/pc386_native_capture_reader --seconds 10 --audio
```

The host needs FFmpeg. `--fps` resamples to the given integer rate. Use
`--native-rate 125875/1796` for fixed-mode DOS VGA at 70.0863 Hz on DE10 when
every guest frame must be preserved. In that mode the host requires consecutive
sequences, checks the exact video and optional PCM clocks, and writes each video
frame once. Screenshots preserve the active pixel grid.
FFV1 recordings keep those pixels and tag a 4:3 display aspect. The host uses
FPGA timestamps to pace frames and reports sequence gaps and repeated output
frames. The PCM samples in the Matroska clip share the video clock;
the host reports any silence it adds at the clip boundaries. Start a new clip
after a VGA mode change. The reader can cap its sampling rate with `--fps` when
the HPS or link cannot sustain the guest rate. Higher resolutions can saturate
the raw transport even on gigabit Ethernet. Use an HDMI grabber for testing the
physical output, effects and overlay. See the [DDR capture layout and ordering
rules](../../docs/pc386-machine-design.md#native-capture-diagnostics).

For throughput testing, `--source-rate` uses the next available guest frame
sequence without a polling rate limit. `--strict` adds a failure on any sequence
gap or output queue overflow. A separate sender drains a bounded queue of
private frame buffers and PCM blocks, so a slow network never blocks the FPGA.
Use the reader's `--tcp-output HOST_IPV4 PORT` to send FVC2/FAC1 directly to a
receiver on the kit LAN. FVC2 adds the FPGA's four-byte little-endian video CRC
between the header and the pixels, so the host validates the copy without
another full traversal on the HPS. Standard output still carries FVC1/FAC1
with the CRC checked by the reader. Feed either stream to the host recorder's
stdin or `--source` command. This is diagnostic plain TCP. The host can encode
while the FPGA continues to drive HDMI from its own presenter.
If the encoder stalls network receipt, record the raw stream to a host file
first and encode with `--input`. Check the sender exit status and intended
duration before accepting the recording. TCP EOF alone only proves that the
connection ended. `--split-cpus CAPTURE_CPU SENDER_CPU` can keep acquisition and
the Ethernet interrupt work on separate HPS CPUs.
For sustained captures, `scripts/pc386_native_capture_receiver.py` takes the SSH
executable, kit hostname and remote reader command. It appends `--tcp-output`
with a host-side listener scoped to that kit LAN and propagates the reader's
exit status. Redirect stdout to a raw file. Its bounded host-memory spool keeps
storage stalls from immediately blocking the socket and reports receipt and
write statistics on stderr.
With split affinity, `--capture-rt` runs only acquisition at the lowest
round-robin real-time priority. After each validated frame it sleeps early,
then polls during a bounded window around the next expected 70 Hz publication.
The profile reports idle polling delays. The sender keeps its existing
scheduling policy.
For network bursts use `--queue-frames` to set the bounded video queue depth.
`--video-size WIDTH HEIGHT` sizes each queue slot for the fixed expected VGA
mode and fails if the mode changes. At 320×400, 64 frame slots use 32.8 MB for
pixels and can absorb up to about 0.9 seconds of sender backlog.

`--profile` writes JSON timing and queue statistics to stderr.
`--discard-video` still copies each frame and checks its token and CRC, then
omits video transport. Compare it with a normal stream to isolate transfer time.
`--persistent-video nc` holds read-only Normal Non-cacheable mappings of the
three pixel ranges. `--persistent-video cached` holds read-only cached mappings
and invalidates the active rows before each acquisition. Both require the
updated DE10 `fes-window` driver and leave the token pages mapped separately
and noncached. The reader still checks the token and CRC after copying.
`--cached-video` uses a read-only `fes-window` mapping for each pixel copy and
revokes it before the next acquisition. It is a profiling control. The profile
reports map, invalidate and revoke costs separately from the copy.

## M5 system

`fes.pc386` is a format-2 `fes.computer` 1.1 development package: fixed 720p60
video, the key-event keyboard, 48 kHz audio, the relative mouse, HPS DDR, the
session-display plane, the ATA hard disk, the `fes.pc386.machine` record and
the wall clock, with
[`pc386_system`](rtl/pc386_system.sv) below the board shell.

- **CPU.** `fes_i386_cpu` with its L1I, L1D and bus interface fills and
  writes back through DDR port 0, guest physical 0 at window offset 64 MiB,
  16 MiB of RAM. Its attribute map is the design's: A0000h-BFFFFh MMIO to the
  VGA, the two ROM ranges read-only, upper RAM on. The machine's I/O, INTA,
  DMA, FLUSH, A20M and INTR ports are wired to the CPU's; I/O and INTA cross a
  small handshake (the machine takes one cycle at a time, and the CPU holds a
  request until its acknowledge). Its reset state is Bochs's. An 8042 or port
  92h reset asserts FLUSH, then holds the CPU at least 4 clocks and until its
  memory is idle; RAM and every device keep their state. There is no NMI and
  no shutdown cycle: a CPU stop (an encoding not built, or a fault inside a
  delivery) leaves it stopped, and the status block shows where.
- **Firmware.** [`pc386_rom`](rtl/pc386_rom.sv) holds the locked BIOS and VGA
  BIOS in 96 KiB of M10K, which
  [`build_pc386_firmware.py`](../../scripts/build_pc386_firmware.py) writes as
  `build/firmware/pc386/pc386-rom.hex`. Until the CPU has its L2 and memory
  router, the L1s fill straight from port 0, so the ROM sits in front of the
  port and answers each read of C0000h-C7FFFh or F0000h-FFFFFh itself, in
  command order. The reset alias at FFFF0000h is the CPU's own mapping onto
  F0000h.
- **Ports.** Port 0 is the CPU's alone. Port 1 is VRAM. Port 2 carries the
  plane, presenter and capture, and at the lowest priority the ATA image:
  the drive's single beats, and the CRC pass's bursts of one sector.
- **Keyboard and mouse.** The mailbox's nine rows go to the 8042's HID row
  model, and each MouseRelative packet to the aux mouse, which takes it once
  the machine is out of reset; the mailbox acknowledges it on that clock.
- **fes.computer 1.1.** The mailbox
  ([`fes_computer_mailbox_core`](../fes-common/rtl/fes_computer_mailbox.v))
  answers identity word 16 with capabilities 16-19 and hands the disk, record
  and wall-clock opcodes to
  [`fes_computer_storage`](../fes-common/rtl/fes_computer_storage.v), as the
  runtime drives them ([computer I/O](../../../libmister-runtime/docs/computer-io.md#ata-hard-disk)):
  - *Disk.* The runtime writes the image into the window at 128 MiB while
    execution is held. Commit's CRC pass ([`pc386_disk`](rtl/pc386_disk.sv))
    reads `sectors` x 512 bytes on port 2 in bursts of a sector, a word per
    beat; while it runs the DDR ports are out of hold, the machine still in
    reset. The drive appears only while the unit is ready, with the committed
    geometry. Freeze raises [`pc386_ata`](rtl/pc386_ata.sv)'s fence: a write
    command, or its next block, waits under BSY, a block the guest has begun
    runs to its end, and the ACK waits for every accepted sector to land with
    its dirty mark. The map survives machine resets; Prepare, Eject and Saved
    clear it.
  - *Record.* Settings words 0, 1 and 3 are the CPU's governor preset,
    frequency override and turbo at launch
    ([speed control](../../docs/i386-cpu-design.md#speed-control)), which the
    CPU samples at its reset, and words 2 and 4-6 its self-modifying-code
    profile and the Sound Blaster's port, IRQ and DMA, at each release. The
    producer sets the governor's `GOV_N`/`GOV_D` (100 kHz of the sealed
    clock) with the other guest rates
    ([governor record](../../../../docs/validation/2026-11-01-pc386-m5-governor/summary.md)).
    The RTC loads CMOS 0Eh-7Fh from the
    record after every reset, then writes its configuration bytes, and every
    byte written to its RAM goes to the record. 00h-0Dh are the clock's
    registers, not RAM: Freeze reads them as the guest does, and a restore
    leaves them to the clock (a missing record's zeros would stop its
    oscillator and select 12-hour time; the wall clock sets the time at every
    launch). The clock is battery-backed, so a machine reset clears only B's
    interrupt enables, SQWE and the flags.
  - *Wall clock.* An applied clock reaches the RTC once its CMOS setup is
    done after release, and the CPU starts after that.
  - *Hold.* The CPU stops at once; the machine resets once the CPU's memory
    is idle and the drive has landed every sector it accepted, after
    `fes_hps_ddr` has taken the hold (`ddr_hold`).
- **Clock.** The system clock is sealed at 61.44 MHz, a multiple of the
  12.288 MHz audio clock and above twice the 28.322 MHz dot clock that the
  scanout needs.
  [`pc386_quartus.py`](../../scripts/pc386_quartus.py)
  `guest_rates()` turns it into every guest time base's N/D; the system
  simulation takes them from there.

The system suite runs `pc386_system` alone with
[`sim/system_tb.cpp`](sim/system_tb.cpp): the three DDR ports on one window
model, the pixel clock throughout, and a host that does what libmister-runtime
does for a library launch, through the GP mailbox and the window only:
identity, the record restore, the wall clock, Prepare, the FreeDOS fixture
into the window, a Commit with a wrong CRC that must leave the unit loading
with its error flag, the right one with DiskInfo polled until ready, and
release. It follows the POST codes, debug text and status words, and reads
the screen from VRAM. The CPU must reach the prompt alone, with no oracle
behind it, and every underflow counter must stay at zero. At the prompt it
types `echo M5:Kb!` through KeyboardEvent requests and requires the echo, then runs
the disk's INPUT.COM ([`sim/input_test.asm`](sim/input_test.asm)): ten
MouseRelative packets must reach its INT 15h C2xx handler as the host's exact
sums (Y counted up) with two left and one right click, and Up, F1, Delete and
Shift+A must reach INT 16h as the BIOS codes them. Then it stops as
the runtime does (disk Freeze, DiskDirty, Saved; record Freeze and reads;
Hold), checks the record (the restored settings and CMOS byte, CMOS 60h-62h,
the configuration bytes and checksum), and makes the record's round trip
through the RTC. Last it sweeps holds across port 2's write bursts, the
capture's: trials release the machine and hold it again a clock later each
time until four holds have cut a burst, and port 2 must take write bursts
again after each (archive DeanoC/fes#1372). A held port is its
guard's, as on a kit: the rest of a cut burst goes with byte enables clear and
read data is hidden (`hold()` in [`pc386_ddr_model.h`](../fes-common/sim/i386/pc386_ddr_model.h)).
The storage suite replays every scenario of the 1.1 golden
exchanges against the mailbox and the storage endpoint. The [1.1 record](../../../../docs/validation/2026-10-31-pc386-m5-computer11/summary.md)
has the seal and the Kit B run through the runtime's library launch, and the
[keyboard and mouse record](../../../../docs/validation/2026-11-01-pc386-m5-input/summary.md)
has this slice's seal and its Kit B run with a remote keyboard and mouse.

**Quartus lane.** The registered producer,
[`tools/build_pc386_product.py`](tools/build_pc386_product.py), seals the
package with Quartus 17.0.2 from the definitions in
[`scripts/pc386_quartus.py`](../../scripts/pc386_quartus.py), labelled as a Quartus build
([Quartus-built cores](../../../../docs/design/quartus-cores.md)). nextpnr
builds of pc386 are parked with archive DeanoC/fes#1235.
- Quartus 17.0.2 rejects some of the machine's and the CPU's SystemVerilog,
  so the core's locked Yosys elaborates `pc386_system` at the guest rates,
  with the ROM's contents, and writes it as Verilog. Memories with more than
  one write port and no `ramstyle` become registers, and flattened names
  become plain identifiers. Quartus reads that netlist and the shell's own
  files, with `QUARTUS` defined: the HDMI I2C pins come from the hard block,
  and `pc386_system` takes no parameters.
- The 128-bit build ID is not in the fit. `fes_build_id_rom` reads it from an
  M10K, which Quartus fits with a fixed placeholder. The producer then writes
  the real ID with `quartus_cdb --update_mif` and `quartus_asm`
  (`scripts/build_id_rom.py`). So the same design has the same placement and
  timing at every commit, and a file that only moves cannot make it miss
  timing. The DE25 pc386 and P5 do the same (`BUILD_ID_ROM` in
  `boards/de25nano/machine/board.py`).
- Every analysis must pass on every clock, and TimeQuest must analyse every
  clock, or the build publishes nothing. The build summary records the fit's
  ALMs, registers, RAM and DSP blocks.
- The build authenticates every tool install the core's `toolchain.lock`
  resolves to (`HIP`, `CUDA`, or CPU-only `OFF`; nextpnr links a GPU runtime
  only for the `HIP` and `CUDA` slots). To provision and select a specific
  slot, pass `GPU_ROUTER=HIP|CUDA|OFF` to `make toolchain-fes-pc386` and
  `--gpu-router HIP|CUDA|OFF` to the producer (use `OFF` on CPU-only hosts
  without a GPU compiler). When `--gpu-router` is omitted, the producer
  selects the first available authenticated slot in `HIP`, `CUDA`, `OFF`
  order. Nothing routes on a GPU. The execution record names the selected
  slot; the design-v2 record keeps the same BUILD_ID when only that
  toolchain choice changes.
- The seal needs a lockstep report of this tree's CPU
  (`--lockstep-report`, or `--with-lockstep` to run one): `scripts/test_fes_i386_lockstep.py
  --netlist`, the default suite over every in-scope file of a full corpus
  download, with the same cache root and router. The
  build refuses to seal unless the report passed and its Yosys program, CPU
  source digest and Yosys (lock, lock digest, router, install binary) are this
  build's, its Verilator is the i386 lock's, and the CPU netlist this build's
  Yosys writes through the seal's passes has the report's digest. The report
  is copied into the output, and `build-summary.json` records it under
  `lockstep` (#1581 S5). Lockstep needs the pinned Bochs and corpus, so it
  runs on the sealing host.
- `--with-lockstep` runs the firmware recipe, the full netlist suite and then
  the seal in one command, through
  [`tools/build_pc386_with_lockstep.py`](tools/build_pc386_with_lockstep.py).
  It selects a private run directory under `build/sim/fes-i386-lockstep-runs`,
  locks the checkout against concurrent product runs and downloads the pinned
  Bochs source and complete corpus when needed, with process caps and heartbeat. It atomically retains the full report, Quartus
  timing and fit reports, project, version, original input record and exact
  package binding. Cache reuse rechecks those bytes against the original Git
  source; missing or mismatched evidence is rejected. Registration alone does
  not qualify a new artifact or satisfy pc386's pending tier-1 gates.

**M4.** The diagnostic package `fes.pc386-diag`, the machine with a bus master
running commands from a DDR ring in the CPU's place, passed every program on
Kit B ([M4 record](../../../../docs/validation/2026-10-28-pc386-m4-diagnostic/summary.md),
[Quartus record](../../../../docs/validation/2026-10-29-pc386-m4-quartus/summary.md)).
M5 replaced it: the CPU now drives the same machine, and the bus master, its
ring, the port fence its machine reset needed, the diagnostic tool and the
nextpnr producer are gone. Its last open exit, the disk round trip with the
runtime, waits on the M0 contracts either way.

## M5 games

The games image is what the acceptance games run in on a kit, as the FogCast
disk builder's image will be
([FreeDOS in the builder](../../docs/pc386-machine-design.md#freedos-in-the-fogcast-disk-builder)).
`build_pc386_freedos_image.py --profile games` writes
`build/sim/fes-pc386/freedos-games.img`: the boot fixture's kernel (2046's
386 FAT12/FAT16 build, built from its release source with
[FDOS/kernel#276](https://github.com/FDOS/kernel/issues/276)'s fix) and
FreeCOM, with HIMEMX 3.38, UMBM from Jemm 5.85, CuteMouse 2.1b4 and MEM 1.12
from their FreeDOS 1.4 package archives, and SHARE built from the kernel
2046 source archive's share tree, in `C:\FDOS\BIN`, pinned in
[`sim/freedos.lock`](sim/freedos.lock). `C:\FDOS\DOC` names the sources
of the two built programs and holds the kernel patch.
- `FDCONFIG.SYS` loads UMBM with `/I=C800-DFFF`, `DOS=UMB`, then HIMEMX high
  with all extended memory as XMS (15,360K on a 16 MiB machine). UMBM hands
  the machine's upper RAM to DOS as upper memory blocks without V86 and then
  unloads; it finds only UMBPCI's tables by itself, so the range is named.
  All 96K of C8000-DFFFF becomes upper memory; E0000-EFFFF is the EMS board's
  frame. Only boot menu entry 3 (below) then loads the
  [EMS driver](#ems-driver) high; entries 1 and 2 have no EMS.
- `AUTOEXEC.BAT` runs [`FESENV.COM`](sim/fesenv.asm) into
  `C:\FDOS\FESENV.BAT` and calls it, so `BLASTER` follows the Sound Blaster
  setting in CMOS 60h-62h at every boot, then loads CuteMouse high and runs
  [`MOUSEDEF.COM`](sim/mousedef.asm). That gives CuteMouse a default event
  handler that is not 0:0, a RETF in the BIOS ROM with mask 0, as Microsoft's
  driver and DOSBox's have. Ultima VII's menu keeps a swapped-out handler only
  if it is not 0:0. After CuteMouse's 0:0 it left its own handler installed,
  and the next program was called at a stale address on every mouse event
  (#1485).
- `FDCONFIG.SYS` has a boot menu of four entries. It takes entry 1 after 3 seconds, so kit
  and simulation runs that press nothing get it (#1526):
  - **Entry 1, the default.** The kernel stays in conventional memory (below).
    `DOSDATA=UMB` moves its data, stacks and LASTDRIVE to upper memory, and
    `FILESHIGH=30`, `BUFFERSHIGH=16` and `SHELLHIGH` move the file handles,
    buffers and FreeCOM there too. MEM shows a largest executable program size
    of 582K (595,808 bytes). That
    is enough for Frontier: Elite 2 (about 594,000) and Serpent Isle's
    published 573K (586,752 bytes). `FILES=30` covers Strike Commander's 25
    (#1525). The games-image MEM simulation requires Serpent Isle's figure
    plus 1,024 bytes, and Frontier's. The full CI tier runs
    `make sim-fes-pc386-mem`, using the Bochs oracle CPU and VGA replay.
  - **Entry 2, more memory.** `DOS=HIGH,UMB`, `FILES=30`, `BUFFERS=16`, for
    programs that need more conventional memory, such as Falcon 3.0
    (614,400 bytes). MEM shows 622K (637,152 bytes). It is not for Ultima
    VII; the next item says why.
  - **Entry 3, EMS.** Entry 1 with the [EMS driver](#ems-driver) high, for
    the titles that need expanded memory (Ultima Underworld, Master of Orion,
    Darklands, Frontier: Elite 2). MEM shows 582K (595,808 bytes), 2,048K
    of EMS and 16K of upper memory used. It is not for Ultima VII, whose menu
    refuses to run while an expanded memory manager is resident.
  - **Entry 4, Windows 3.x.** Entry 2 with FreeDOS's SHARE loaded high
    (`INSTALLHIGH`, 7K of upper memory: 6,768 bytes). WIN386's DOSMGR runs on FreeDOS
    only with a SHARE resident (#1725). MEM shows 622K (637,152 bytes). The
    games' entries leave SHARE out, so their file opens do not pass through
    its sharing checks. Windows also needs `InDOSPolling=TRUE`, and no
    `device=ifsmgr.386`, `vcache.386` or `vshare.386` lines, in `[386Enh]`
    of the user's own `SYSTEM.INI`
    ([record](../../../../docs/validation/2026-11-12-pc386-freedos-2046/summary.md)).
    Deletes and renames work under this SHARE; FreeDOS 1.4's SHARE 08/2006a
    failed them all (#1777, `--suite share`).
- HIMEMX picks its A20 method by itself. POST hands DOS a machine with A20
  off ([A20 and CPU reset](../../docs/pc386-machine-design.md#a20-and-cpu-reset)),
  so HIMEMX takes port 92h ("Fast A20 method used"), and XMS function 04h
  (global disable A20) turns A20 off again. A HIMEMX that finds A20 already
  on takes its "Always on" method, under which 04h always fails.
- No `DOS=HIGH` by default: with the kernel in the HMA, its entry code enables A20 with
  XMS function 05h whenever a program has left it off and never releases it,
  so HIMEMX's lock count stays above zero and function 04h fails. Ultima
  VII's Voodoo memory manager calls 04h as it exits and stops
  (`freexmm.c` / `Program terminated by code.`) when it fails (#1409). Both
  calls are fixed in the pinned binaries: the kernel's `_ENABLEA20` uses 05h,
  and HIMEMX's 04h refuses while `a20_locks` is not zero.
- The upper memory blocks also keep Ultima VII's memory check working from
  the prompt. Its MAINMENU.EXE measures DOS memory as the last two blocks of
  the memory chain. FreeCOM 0.86 keeps its master environment (and, while a
  program runs, its copy) in the last block of conventional memory when
  there is no upper memory, where MAINMENU then counts only the memory above
  itself and reports `Ultima VII requires 561144 bytes of DOS memory!`. With
  upper memory FreeCOM puts both there, and with the UMB link off, as DOS
  leaves it for programs, conventional memory ends in free memory.

The images are test fixtures and are never distributed. The games
themselves are user-supplied and go onto the reusable game drives, which stay
outside the repository ([game drives](../../docs/pc386-game-drives.md)). The [games record](../../../../docs/validation/2026-11-01-pc386-m5-games/summary.md)
has the kit runs.

Windows for Workgroups 3.11 is a standing check beside the acceptance games:
a kit acceptance (`scripts/pc386_wfw_kit_acceptance.py`: Program Manager, a
mouse click, a DOS window and a Notepad save read back from the disk) on each
CPU slice's or machine change's seal, and the periodic `--suite wfw`
simulation ([Windows corpus](../../docs/pc386-windows-corpus.md)).

## EMS driver

[`FESEMS.SYS`](sim/fesems.asm) is FES's LIM EMS 4.0 driver for the
[EMS board](../../docs/pc386-machine-design.md#ems-board), MIT-licensed and
assembled from source by the games-image builder. No open-licensed driver
for the board's interface exists: Lo-tech's LTEMM is under the Standard
Lo-tech Licence. The games image's boot menu entry 3 loads it with
`DEVICEHIGH=C:\FDOS\BIN\FESEMS.SYS` after HIMEMX; its resident part is about
4.1 KiB. Entry 1 does not, because Ultima VII refuses to start while an
expanded memory manager is resident.

- It reads the board from CMOS 63h-65h and does not install when 63h is 0.
- At load it writes zeros through every board page and checks a marker at
  each page's ends, then prints `FESEMS:  2048K of EMS at E000h, registers at
  0260h`.
- 64 handles, handle 0 the operating system's. Raw and standard pages are both
  16 KiB.
- Functions: 40h-48h, 4Bh-4Fh, 50h (map multiple, by page number or
  segment), 51h, 52h (volatile only; non-volatile answers 91h), 53h, 54h,
  57h (move and exchange, overlapping moves in the safe direction), 58h,
  59h, 5Ah, 5Bh (register set 0 only, with the OS/E's save area), 5Ch and
  5Dh (its key disables and enables 59h and 5Bh). 49h, 4Ah, 55h and
  56h answer 84h and write `FESEMS: function <AX>` to port E9h.

## Not built yet

The main branch package does not yet include the HID nine-row keyboard model,
typematic repeat or `fes.mouse.relative` wiring. The M5 Kit B runs recorded in
the [games record](../../../../docs/validation/2026-11-01-pc386-m5-games/summary.md)
used the separate sealed package from #1335, which includes those inputs. Those
runs are historical and do not qualify this RTL update. Turbo while running
(archive DeanoC/fes#1358) and the CPU's L2 also
remain unbuilt.
