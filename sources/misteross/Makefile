.DEFAULT_GOAL := help

EXP ?= 010_blinky
BUILD ?= oss
PYTHON ?= python3
VERILATOR ?= verilator
# Older supported Verilator releases do not define these warning categories.
VERILATOR_PROCASSINIT = $(shell $(VERILATOR) -Wno-PROCASSINIT --version >/dev/null 2>&1 && echo -Wno-PROCASSINIT)
VERILATOR_SIMILARNAME = $(shell $(VERILATOR) -Wno-SIMILARNAME --version >/dev/null 2>&1 && echo -Wno-SIMILARNAME)
# Lint Verilator 5.054 raises on simulations, waived per file or signal in
# sim/verilator-5054.vlt; every Verilator recipe loads it. Empty for a
# Verilator that predates its rules.
VERILATOR_WAIVERS = $(shell $(PYTHON) scripts/verilator_waivers.py "$(VERILATOR)")
# --public makes everything public on purpose; 5.054 warns that this costs
# optimization. The waiver must come before --public to cover it.
VERILATOR_UNOPTPUBLIC = $(shell $(VERILATOR) -Wno-UNOPTPUBLIC --version >/dev/null 2>&1 && echo -Wno-UNOPTPUBLIC)
PROGRAM_TRANSPORT ?= jtag
PROGRAMMER ?=
PROGRAM_CABLE ?=
PROGRAM_CABLE_INDEX ?=
PROGRAM_EXPECTED_BOARD ?=
PROGRAM_DRY_RUN ?=
PACKAGE_MANIFEST ?=
PACKAGE_RBF ?=
PACKAGE_OUTPUT ?= $(CURDIR)/build/packages
CACHE_ROOT ?=
GPU_DEVICES ?= 0

FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE := $(strip $(if $(FES_TOOLCHAIN_CACHE_ROOT),$(FES_TOOLCHAIN_CACHE_ROOT),$(CACHE_ROOT)))
FES_TOOLCHAIN_CACHE_ENV = $(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE),FES_TOOLCHAIN_CACHE_ROOT="$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",)

ifneq ($(strip $(FES_TOOLCHAIN_CACHE_ROOT)),)
ifneq ($(strip $(CACHE_ROOT)),)
ifneq ($(strip $(FES_TOOLCHAIN_CACHE_ROOT)),$(strip $(CACHE_ROOT)))
$(error misteross: CACHE_ROOT and FES_TOOLCHAIN_CACHE_ROOT must agree when both are set)
endif
endif
endif

# Pass operator-selected programming settings through the environment.  This
# avoids interpolating host/user values into a shell command; program.py does
# the strict validation before creating any subprocess.
export EXP BUILD   PROGRAM_TRANSPORT   PROGRAMMER   PROGRAM_CABLE PROGRAM_CABLE_INDEX PROGRAM_EXPECTED_BOARD  PROGRAM_DRY_RUN

help:
	@printf '%s\n' \
		"Open MiSTer OSS Cyclone V toolchain" \
		"" \
		"Two jobs (do not mix them):" \
		"  OSS place-and-route experiments   docs/oss-pnr.md" \
		"  FES core update or new core       docs/cores.md" \
		"" \
		"Public targets:" \
		"  toolchain  Build or locate the pinned repository-local OSS tools" \
		"  toolchain-fes  Build the repository-local HIP toolchain from toolchain.lock" \
		"  toolchain-fes-pcxt  Provision the PC/XT diagnostic toolchain (PCXT_GPU_ROUTER=HIP or CUDA)" \
		"  toolchain-fes-menu  Provision the FES menu toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-pong  Provision the FES Pong toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-zx81  Build the repository-local HIP toolchain for the standard FES ZX81 socket" \
		"  toolchain-fes-coleco  Build the Coleco v2 SGM toolchain" \
		"  toolchain-fes-sms  Provision the FES SMS HIP toolchain (per-core lock)" \
		"  toolchain-fes-sg1000  Provision the FES SG-1000 HIP toolchain (per-core lock)" \
		"  toolchain-fes-apple2  Provision the FES Apple II HIP toolchain (per-core lock)" \
		"  toolchain-fes-c64  Provision the FES C64 HIP toolchain (per-core lock)" \
		"  toolchain-fes-riscv  Provision the FES RISC-V toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-pc386  Provision the pc386 toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-i386  Provision the i386 lock's shared slot, OFF lane, whose Verilator the i386 sims use (needs CACHE_ROOT)" \
		"  doctor     Report host, toolchain, optional Quartus, and hardware readiness" \
		"  doctor-strict  Require host and OSS readiness (Quartus/hardware optional)" \
		"  sim        Simulate an experiment with the Verilator lane" \
		"  sim-pong   Test the standalone Pong game logic (no board wrapper)" \
		"  sim-fes-application  Test shared application endpoints and I2S audio" \
		"  sim-fes-video-parts  Test direct and scanline video parts through the physical socket" \
		"  build-fes-coleco-video  Seal the separate Coleco video development shell" \
		"  build-fes-video-part  Build VIDEO_VARIANT=direct|scanlines against VIDEO_SHELL and VIDEO_PACKAGE" \
		"  sim-fes-ramtest  Test the RAM tester against SDRAM and HPS DDR models, holds and identity" \
		"  sim-fes-sdram    Check the shared SDRAM controller at every board rate (-smoke: short set)" \
		"  build-fes-ramtest-100  Seal the OSS 100 MHz SDRAM and HPS DDR tester (GPU_ROUTER=HIP|CUDA, default HIP)" \
		"  toolchain-fes-ramtest  Provision the FES RAM Tester toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-atari-st  Provision the Atari ST OSS toolchain (per-core lock)" \
		"  build-fes-ramtest-quartus  Quartus (cores/fes-ramtest/quartus.lock) SDRAM and HPS DDR tester at 100 MHz (RAMTEST_MHZ=50|120|133|143|167 for a sweep rate)" \
		"  sim-fes-splash  Test HDMI splash logo, motion and ADV7513 I2C board path" \
		"  build-fes-splash  Produce splash RBF + native-inputs provenance (OSS, not a play package)" \
		"  sim-fes-pong  Test the FES GP mailbox and fixed 720p Pong shell" \
		"  sim-fes-zx81  Test the ZX81 machine, GP mailbox, raster and live DDR session display (BASIC benches need FES_ZX81_ROM=)" \
		"  sim-fes-zx81-diagnostic  Boot the open ZX81 diagnostic firmware: display, keyboard, LOAD/SAVE, RAMTOP (no ROM)" \
		"  sim-fes-zx81-rom  Read the ZX81 machine ROM port for FES_ZX81_ROM, the 8 KiB BASIC image" \
		"  sim-fes-zx81-expansion  Test vacant 1 KiB and validation-cart RAMTOP on the Z80-like edge" \
		"  sim-fes-machine-model  Check a core refuses a model or memory size it does not have" \
		"  sim-fes-zx81-variants  Probe family variants and verify the ZX80 tape load address" \
		"  c64-openrom  Assemble FES Open C64 into build/c64-openrom/c64-firmware.bin (36864 bytes)" \
		"  sim-fes-c64-openrom[-ntsc]  Boot the free C64 firmware and run BASIC and a D64 through the native 1541" \
		"  zx81-openrom  Assemble the open ZX81 ROM: build/zx81-openrom/zx81-openrom.bin (8192 bytes)" \
		"  sim-fes-zx81-openrom  Run the open ZX81 ROM on 1 KiB, 16 KiB and NTSC TS1000 machines: display, keys, BASIC, SAVE, LOAD, autostarted system-variable code" \
		"  zx80-openrom  Assemble the open ZX80 ROM: build/zx80-openrom/zx80-openrom.bin (4096 bytes)" \
		"  sim-fes-zx80-openrom  Replay Sinclair probes and the prog3.o LOAD fixture on ZX80 RTL with the open ROM" \
		"  sim-fes-coleco  Test the FES application ColecoVision slice and native controller ports" \
		"  sim-fes-native-video  Test native frame capture, Direct/Scanlines and clock crossing" \
		"  sim-fes-display-plane  Test the shared session-display blend, latency, raster lock and fault return" \
		"  sim-fes-native-socket  Test both native parts through their physical socket wrapper" \
		"  build-fes-coleco-native-video  Seal the native-pixel shell requiring a linked video part" \
		"  sim-fes-coleco-native  Test actual registered Coleco VDP native pixels and inline board path" \
		"  sim-fes-coleco-session  Test the Coleco mailbox, native part raster and live DDR session display" \
		"  synth-fes-native-video  Diagnostic locked synthesis, requires CACHE_ROOT; no route/seal" \
		"  sim-fes-6502  Check shared NMOS arithmetic and undocumented bus cycles" \
		"  sim-fes-z80  Test original NMOS and documented fast Z80 RTL" \
		"  sim-fes-m68000  Test the shared cycle-accurate 68000" \
		"  sim-fes-arm     Test the shared ARM and Thumb processor" \
		"  sim-fes-m68020  Test the shared 68EC020 and 68EC030" \
		"  sim-fes-pcp5  Exercise the DE25 Pentium-class integer and x87 execution engine" \
		"  sim-fes-de25-x87  Check the standalone DE25 x87 arithmetic pipeline against host x87" \
		"  sim-fes-de25-combined  Run the DE25 combined ZX81 client proof (native client only)" \
		"  sim-fes-de25-combined-full  Run the DE25 combined ZX81 client proof with the native and AArch64 clients" \
		"  sim-fes-sh4  Test the Dreamcast SH-4 and Holly simulations" \
		"  sim-fes-aica-sdram  Test the Dreamcast wave RAM through the shared SDRAM controller" \
		"  sim-fes-riscv  Test the original RV32I CPU, the fes.riscv system and its board shell" \
		"  sim-fes-m68070  Test the original SCC68070 CPU and its on-chip units" \
		"  sim-fes-cdi     Test the CD-i processor and system controller" \
		"  build-fes-riscv  Seal FES RISC-V (CACHE_ROOT= for shared cache, GPU_ROUTER=HIP|CUDA, default HIP)" \
		"  sim-fes-tms9918-timing  Check the shared ~60 Hz NTSC raster enable across Coleco clock rates" \
		"  sim-fes-coleco-oss  Test the OSS-conditional ColecoVision RAM and shell paths" \
		"  sim-fes-coleco-sgm-integrated  Test the v2 SGM module and shell RAM through CPU/socket cycles" \
		"  sim-fes-coleco-unit[-oss]  Run focused Coleco unit/CPU simulations" \
		"  sim-fes-coleco-board-CASE[-oss]  Run one board case: graphics stream interactive controllers vdp-io sprites" \
		"  sim-fes-coleco-quartus  Test RAM/media with supplied Quartus 17 models and Icarus" \
		"  coleco-diagnostic  Generate the open Coleco Graphics I cartridge and reference image" \
		"  coleco-sprite-diagnostic  Generate the open Coleco Graphics II sprite cartridge and reference image" \
		"  build-fes-zx81-quartus  Seal the ZX81 package with Quartus Lite (QUARTUS_ROOTDIR=, CACHE_ROOT=)" \
		"  build-fes-zx81  Seal FES ZX81 HIP (CACHE_ROOT=; BEST_FMAX=1 GPU_DEVICES=1 uses one selected GPU)" \
		"  build-fes-coleco-quartus  Quartus oracle (quartus.lock) package for FES ColecoVision" \
		"  build-fes-coleco  Seal FES ColecoVision v2 socket with HIP (CACHE_ROOT=)" \
		"  sim-fes-sg1000  Test the FES application SG-1000 machine (Coleco sibling)" \
		"  sim-fes-sg1000-oss  Test OSS-conditional SG-1000 registered media, RAM and VDP" \
		"  sim-fes-sg1000-rom-link  Test the sealed 16 KiB SG-1000 ROM path" \
		"  sim-fes-sg1000-quartus  Test SG-1000 RAM/media with supplied Quartus 17 models and Icarus" \
		"  sg1000-diagnostic  Generate the open SG-1000 Graphics I cartridge and reference image" \
		"  build-fes-sg1000-quartus  Quartus oracle (quartus.lock) package for FES SG-1000" \
		"  build-fes-sg1000  Seal FES SG-1000 with HIP nextpnr/Mistral (Coleco lock; CACHE_ROOT= for shared cache)" \
		"  sim-fes-sms  Test the FES SMS blob-stream mailbox, 32KiB map, SN76489 and HDMI I2S (fes.sms)" \
		"  sim-fes-sms-oss  Test SMS ROM-link mailbox capabilities/rejections and OSS-conditional media, RAM and VDP" \
		"  sim-fes-sms-rom-link-mailbox  Test SMS ROM-link mailbox capabilities and rejected media commands" \
		"  sim-fes-sms-quartus  Test SMS RAM/media with supplied Quartus 17 models and Icarus" \
		"  sms-diagnostic  Generate the open Master System Mode 4 cartridge and reference image" \
		"  build-fes-sms-quartus  Quartus oracle (quartus.lock) package for FES Master System (fes.sms)" \
		"  build-fes-sms  Seal FES Master System with HIP nextpnr/Mistral (Coleco lock; CACHE_ROOT= for shared cache)" \
		"  build-fes-pong  Seal FES Pong (CACHE_ROOT= for shared cache, GPU_ROUTER=HIP|CUDA, default HIP)" \
		"  apple2-diagnostic  Generate the open Apple II firmware, synthetic disk and reference frames" \
		"  sim-fes-apple2  Test the fes.computer mailbox, Apple II machine/Disk II and board shell" \
		"  sim-fes-apple2-mailbox  Replay the fes.computer golden exchanges against the shared endpoint" \
		"  sim-fes-apple2-machine  Boot the open diagnostic and synthetic disk; compare every frame" \
		"  sim-fes-apple2-board  Drive top.v through the mailbox: HID keys, live disk insert/eject, reset" \
		"  sim-fes-apple2-cpu  Check IRQ, JSR and read-modify-write on the Apple II motherboard" \
		"  build-fes-apple2  Seal FES Apple II (format 3 firmware map, four slot sockets) with HIP (CACHE_ROOT=)" \
		"  c64-diagnostic  Generate the open C64 firmware, font and synthetic D64" \
		"  sim-fes-c64-session  Check actual C64 VIC raster and the shared DDR session plane" \
		"  sim-fes-c64  Boot the open C64 diagnostic: cartridges, keyboard, joystick and D64" \
		"  sim-fes-c64-joyports  Check that each C64 joystick port reads only its own gamepad player" \
		"  sim-fes-c64-sid  Check digital SID state and MOS6581/MOS8580 audio" \
		"  sim-fes-c64-ba-timing  Check CPU retirement at VIC BA phase boundaries" \
		"  sim-fes-pcxt  Test the PC/XT ISA fabric, waits, IRQ and DMA transactions" \
		"  sim-fes-pcxt-machine  Test the XT machine, including speaker output and recovery" \
		"  sim-fes-pcxt-fdc  Test the XT floppy adapter over ISA/DMA" \
		"  sim-fes-pcxt-write  Test floppy sector staging and disk arbitration" \
		"  sim-fes-pcxt-dos-write  Test guest writes and floppy snapshot restore" \
		"  sim-fes-pcxt-media  Test runtime XT floppy upload, replacement and diagnostic" \
		"  sim-fes-pcxt-mailbox  Test the PC/XT media identity and mailbox handshake" \
		"  sim-fes-pcxt-dos  Test XT BIOS POST and boot the pinned FreeDOS floppy (downloads fixtures)" \
		"  pcxt-fes-bios       Assemble the original 8 KiB FES XT BIOS" \
		"  sim-fes-pcxt-fes-bios  Boot FreeDOS with the original FES XT BIOS" \
		"  sim-fes-pcxt-fes-bios-services  Exercise the original XT BIOS services directly" \
		"  sim-fes-pcxt-com  Run a DOS executable on the XT machine" \
		"  sim-fes-pcxt-game  Test Digger with PCXT_DIGGER_EXE=<local executable>" \
		"  sim-fes-pc286  Run the first-party 286 silicon trace replay and SPK286 speaker control" \
		"  sim-fes-pc286-protected-dos  Run protected-mode guests and launch PM.COM from FreeDOS" \
		"  sim-fes-pc286-at-dos  Boot pinned FreeDOS through the native 286 AT fabric" \
		"  sim-fes-pc286-at-slow-ata  Check a delayed ATA read on the native 286 AT fabric" \
		"  sim-fes-pc286-at-timeout  Check the bounded BIOS error for an unresponsive ATA disk" \
		"  pc286-fes-bios  Assemble the experimental GPLv3 AT/286 system ROM" \
		"  sim-fes-pc286-fes-bios  Check FES AT/286 POST and boot FreeDOS with native VGA and ATA" \
		"  pc286-fes-vga   Assemble the original 80286 ISA VGA ROM" \
		"  sim-fes-pc286-fes-vga  Boot FreeDOS and verify the original VGA/286 services" \
		"  build-fes-pc286  Quartus DE10 PC/AT 286 package (real mode)" \
		"  pc286-dos-disk  Create a local bootable FreeDOS ATA disk for PC286" \
		"  sim-fes-pc386  Check pc386 devices, the fes.computer 1.1 exchanges, audio, OPL2, presenter and display plane on port 2" \
		"  sim-fes-pc386-boot  Boot the Bochs BIOS and FreeDOS on the pc386 machine with the oracle CPU; replay its VGA trace" \
		"  sim-fes-pc386-fesenv  Boot the games image and check FESENV sets BLASTER from CMOS" \
		"  sim-fes-pc386-mem  Boot the games image and check MEM's largest executable program size" \
		"  sim-fes-pc386-a20  Run A20TEST.COM on the boot and games images: A20 off at boot, the BIOS's A20 calls, HIMEMX's method" \
		"  sim-fes-pc386-c2xx  Run C2TEST.COM: INT 15h C2xx mouse resets with key and aux bytes at the 8042, and while keys are typed" \
		"  sim-fes-pc386-wait  Run WAITTEST.COM: INT 15h AH=86h waits return in their time (PIT counter 1 at 15.09 us)" \
		"  sim-fes-pc386-scroll  Run SCROLLT.COM at the FreeDOS prompt on the oracle and RTL CPUs" \
		"  sim-fes-pc386-speaker  Run SPKTEST.COM: PIT counter 2 in mode 3 from POST, and a count-only speaker carrier" \
		"  sim-fes-pc386-cpu-profile  Run CPUPROF.COM on the oracle, then a machine_tb --cpu-profile window on the RTL" \
		"  sim-fes-pc386-system  Boot FreeDOS on pc386_system, the M5 machine with fes_i386_cpu, to the prompt (about an hour)" \
		"  sim-fes-pc386-sound  Boot FreeDOS and run the audio start-up exercise; writes sound.wav" \
		"  sim-fes-pc386-vga  Check the pc386 presenter and plane, run the VGA test disk, replay its VGA trace against Bochs" \
		"  sim-fes-pc386-vbe  Check pc386 DISPI VBE register limits and display output against Bochs" \
		"  synth-fes-pc386  Synthesize and pack the pc386 machine without the CPU (needs CACHE_ROOT)" \
		"  build-fes-pcxt-dos  Quartus PC/XT DOS package (QUARTUS_ROOTDIR and pinned Yosys)" \
		"  sim-fes-atari-st  Test the Atari 520ST CPU, memory, peripherals, media and video" \
		"  build-fes-atari-st  Seal the Atari 520ST with HIP nextpnr (ST_VIDEO_OUTPUT=direct|scanlines)" \
		"  build-fes-atari-st-card  Seal a probe in ST_SHELL/ST_PACKAGE socket 1" \
		"  fetch-fes-atari-st-emutos  Fetch the pinned free 192 KiB EmuTOS test ROM" \
		"  sim-fes-atari-st-emutos-memory  Boot EMUTOS_ROM through SDRAM and capture HDMI RGB" \
		"  atari-st-diagnostic  Generate two original 192 KiB 68000 firmware inputs" \
		"  build-fes-c64  Seal the Commodore 64 package (CACHE_ROOT=)" \
		"  oss        Build an experiment with the open-source FPGA lane" \
		"  export-core-package  Seal a format-2 package directory and .fcore archive" \
		"  program    Explicit JTAG SRAM maintenance diagnostic" \
		"  clean      Remove generated output for an experiment" \
		"" \
		"Variables: EXP=010_blinky BUILD=oss PYTHON=python3" \
		"  CACHE_ROOT= optional shared toolchain cache root for build-fes-pong/zx81/coleco/sg1000/sms" \
		"  PACKAGE_MANIFEST/PACKAGE_RBF required for export-core-package; PACKAGE_OUTPUT defaults to build/packages" \
		"  PROGRAM_TRANSPORT=jtag; normal package loads use FogCast" \
		"  PROGRAM_EXPECTED_BOARD is required for every non-dry action (de10nano)" \
		"  PROGRAM_CABLE_INDEX is rejected for USB-Blaster II" \
		"  PROGRAMMER/PROGRAM_SSH/PROGRAM_SCP/PROGRAM_CABLE are optional; PROGRAM_DRY_RUN=1 is the safe default (0/false for live)"

define require_exp
	@if ! printf '%s\n' "$$EXP" | grep -Eq '^[0-9][0-9][0-9]_[a-z0-9_]+$$'; then \
		printf 'invalid EXP: %s\n' "$$EXP" >&2; \
		exit 2; \
	fi
endef

define require_local_sim
	@if [ -n "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)" ]; then \
		printf '%s\n' 'misteross: shared toolchain cache is unsupported for Make simulation targets; use an FES Python recipe or unset FES_TOOLCHAIN_CACHE_ROOT for the local simulation lane' >&2; \
		exit 2; \
	fi
endef

# GNU Make adds jobserver and verbosity controls to MAKEFLAGS/MFLAGS.  They
# describe this parent invocation, not the immutable shared compiler lane;
# clear them only for shared subprocesses while preserving the requested JOBS
# setting used by bootstrap.  CACHE_ROOT selects the FES producer shared
# path via --cache-root; FES_TOOLCHAIN_CACHE_ROOT remains the bootstrap
# shared-cache selector.  Either one must drop parent Make flags.
SHARED_MAKE_ENV = $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT)$(CACHE_ROOT)),MAKEFLAGS= MFLAGS= ,)
FES_SHARED_MAKE_ENV = $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),MAKEFLAGS= MFLAGS= ,)

# Reject an explicitly requested legacy simulation goal while Make is still
# parsing the graph.  This runs before any prerequisite (including diagnostic
# ROM generation) can write output; the recipe guard above also covers an
# indirect invocation through a future aggregate target.
ifneq ($(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),)
_SHARED_LEGACY_SIM_GOALS := $(filter sim sim-pong sim-fes-riscv sim-fes-pong sim-fes-zx81 sim-fes-zx81-smoke sim-fes-zx81-session sim-fes-display-plane sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save sim-fes-zx81-diagnostic sim-fes-zx81-bus sim-fes-zx81-expansion sim-fes-zx81-variants sim-fes-zx81-openrom sim-fes-zx80-openrom sim-fes-coleco sim-fes-coleco-% sim-fes-tms9918-timing sim-fes-sg1000 sim-fes-sg1000-oss sim-fes-sg1000-rom-link sim-fes-sg1000-quartus sim-fes-sms sim-fes-sms-oss sim-fes-sms-rom-link-mailbox sim-fes-sms-quartus sim-fes-splash sim-fes-ramtest sim-fes-apple2 sim-fes-apple2-% sim-fes-c64 sim-fes-c64-% sim-fes-6502 sim-fes-6502-functional sim-fes-6502-vectors sim-fes-z80 sim-fes-z80-timing sim-fes-spectrum sim-fes-spectrum-% sim-fes-atari-st sim-fes-atari-st-%,$(MAKECMDGOALS))
ifneq ($(strip $(_SHARED_LEGACY_SIM_GOALS)),)
$(error misteross: shared toolchain cache is unsupported for Make simulation targets; unset FES_TOOLCHAIN_CACHE_ROOT for the local simulation lane)
endif
endif

.PHONY: toolchain toolchain-fes toolchain-fes-menu toolchain-fes-pong toolchain-fes-zx81 toolchain-fes-coleco toolchain-fes-sg1000 toolchain-fes-sms toolchain-fes-apple2 toolchain-fes-c64 toolchain-fes-riscv toolchain-fes-pc386 toolchain-fes-i386 toolchain-fes-ramtest toolchain-prune toolchain-check doctor doctor-strict sim sim-pong sim-fes-pong sim-fes-zx81 sim-fes-zx81-session sim-fes-zx81-rom sim-fes-zx81-bus sim-fes-zx81-expansion sim-fes-coleco sim-fes-coleco-oss sim-fes-tms9918-timing sim-fes-sg1000 sim-fes-sg1000-oss sim-fes-sg1000-rom-link sim-fes-sg1000-quartus sg1000-diagnostic sim-fes-sms sim-fes-sms-oss sim-fes-sms-rom-link-mailbox sim-fes-sms-quartus sms-diagnostic sim-fes-c64 c64-diagnostic sim-fes-splash build-fes-splash build-fes-zx81-quartus build-fes-zx81 build-fes-coleco-quartus build-fes-coleco build-fes-sg1000-quartus build-fes-sg1000 build-fes-sms-quartus build-fes-sms build-fes-pong build-fes-c64 oss export-core-package program clean

sim-pong:
	$(require_local_sim)
	@mkdir -p build/sim/pong
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module pong_game -Wall -GCLOCK_HZ=8000 \
		--Mdir "$(CURDIR)/build/sim/pong" cores/pong/rtl/pong_game.sv "$(CURDIR)/cores/pong/sim/tb.cpp"
	@build/sim/pong/Vpong_game

.PHONY: sim-fes-application sim-fes-splash build-fes-splash sim-fes-ramtest build-fes-ramtest-100 build-fes-ramtest-quartus
sim-fes-ramtest:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_ramtest.py

.PHONY: sim-fes-m68000
sim-fes-m68000:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/m68000 test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-m68000"

.PHONY: sim-fes-arm
sim-fes-arm:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/arm test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-arm"

.PHONY: sim-fes-m68020
sim-fes-m68020:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/m68020 test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-m68020"

.PHONY: sim-fes-sdram sim-fes-sdram-smoke
sim-fes-sdram:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_sdram.py --tier full --verilator "$(VERILATOR)"

sim-fes-sdram-smoke:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_sdram.py --tier smoke --verilator "$(VERILATOR)"

.PHONY: sim-fes-de25-ramtest sim-fes-de25-clktest sim-fes-clock
sim-fes-de25-ramtest:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/ramtest_managed/sim.py

sim-fes-de25-clktest:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/clktest/sim.py

.PHONY: sim-fes-de25-cdi
sim-fes-de25-cdi:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/cdi/sim.py

.PHONY: sim-fes-m68070
sim-fes-m68070:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_m68070.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-cdi
sim-fes-cdi:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_cdi.py --verilator "$(VERILATOR)"

sim-fes-clock:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_clock.py --verilator "$(VERILATOR)"

build-fes-ramtest-100:
	$(FES_SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_ramtest.py $(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE),--cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

build-fes-ramtest-quartus:
	$(PYTHON) scripts/build_fes_ramtest_quartus.py

sim-fes-application:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_application.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-pcp5
sim-fes-pcp5:
	$(MAKE) -C cores/fes-pcp5 sim
	$(PYTHON) -m unittest discover -s boards/de25nano/pcp5 -p 'test_*.py'

.PHONY: sim-fes-de25-x87
sim-fes-de25-x87:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/x87/run.py --verilator "$(VERILATOR)"

# The DE25 combined client proof: the runtime's DE25 computer and PR control
# code against the ZX81 RTL. Pull requests that change its inputs run the native
# client; the nightly's full target adds the AArch64 client under QEMU (Ubuntu:
# g++-aarch64-linux-gnu qemu-user-static).
.PHONY: sim-fes-de25-combined sim-fes-de25-combined-full
sim-fes-de25-combined sim-fes-de25-combined-full:
	$(require_local_sim)
	rm -rf build/sim/$@
	$(PYTHON) boards/de25nano/link-proof/zx81-computer/proof.py --allow-working-copy \
		$(if $(filter %-full,$@),,--native-only) --verilator "$(VERILATOR)" --output build/sim/$@

.PHONY: sim-fes-video-parts build-fes-coleco-video build-fes-video-part
sim-fes-video-parts:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_video_parts.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-display-plane
sim-fes-display-plane:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_display_plane.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-native-video
sim-fes-native-video:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_native_video.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-coleco-native synth-fes-native-video
sim-fes-coleco-native:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_coleco_native.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-coleco-session
sim-fes-coleco-session:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_coleco_session.py --verilator "$(VERILATOR)"

synth-fes-native-video:
	@test -n "$(CACHE_ROOT)" || { echo 'Set CACHE_ROOT to the authenticated compiler cache'; exit 1; }
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/synth_fes_native_video.py --cache-root "$(CACHE_ROOT)"

build-fes-coleco-video:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_coleco_socket_v2.py --root "$(CURDIR)" --video-socket$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: build-fes-coleco-native-video sim-fes-native-socket
build-fes-coleco-native-video:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_coleco_socket_v2.py --root "$(CURDIR)" --native-video-socket$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

sim-fes-native-socket:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_native_socket.py --verilator "$(VERILATOR)"

VIDEO_VARIANT ?= direct
build-fes-video-part:
	@test -n "$(VIDEO_SHELL)" -a -n "$(VIDEO_PACKAGE)" || { echo 'Set VIDEO_SHELL and VIDEO_PACKAGE to the exact frozen producer output and sealed package'; exit 1; }
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_video_part.py --root "$(CURDIR)" --shell "$(VIDEO_SHELL)" --package "$(VIDEO_PACKAGE)" --variant "$(VIDEO_VARIANT)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

sim-fes-splash:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_splash.py --verilator "$(VERILATOR)"

build-fes-splash:
	$(PYTHON) scripts/build_fes_splash.py

sim-fes-pong:
	$(require_local_sim)
	@mkdir -p build/sim/fes-pong-gp
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_gp -Wall \
		-Icores/fes-pong/generated \
		--Mdir "$(CURDIR)/build/sim/fes-pong-gp" \
		cores/fes-pong/rtl/fes_gp.v "$(CURDIR)/cores/fes-pong/sim/gp_tb.cpp"
	@build/sim/fes-pong-gp/Vfes_gp "$(CURDIR)/cores/fes-pong/generated/persistence-exchanges.json"
	@mkdir -p build/sim/fes-pong-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_pong_core -Wall \
		-Icores/fes-pong/generated \
		--Mdir "$(CURDIR)/build/sim/fes-pong-video" \
		cores/fes-pong/rtl/top.v cores/fes-common/rtl/fes_video_720p.v \
		cores/pong/rtl/pong_game.sv "$(CURDIR)/cores/fes-pong/sim/video_tb.cpp"
	@build/sim/fes-pong-video/Vfes_pong_core
	@mkdir -p build/sim/fes-pong-board
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module top -Wall --public-flat-rw \
		-Icores/fes-pong/generated \
		--Mdir "$(CURDIR)/build/sim/fes-pong-board" \
		cores/fes-pong/sim/board_models.v cores/fes-pong/rtl/top.v \
		cores/fes-pong/rtl/fes_gp.v cores/fes-common/rtl/fes_video_720p.v \
		cores/pong/rtl/pong_game.sv "$(CURDIR)/cores/fes-pong/sim/board_tb.cpp"
	@build/sim/fes-pong-board/Vtop

.PHONY: sim-fes-zx81-bus sim-fes-zx81-expansion
sim-fes-zx81-bus:
	$(require_local_sim)
	@for cart in ram16k zonx qs_chrs; do \
		name=$$cart; if [ $$cart = qs_chrs ]; then name=qs; fi; \
		mkdir -p build/sim/fes-zx81-bus-$$name; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module expansion_bus_harness -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND \
		-Wno-PINCONNECTEMPTY -Wno-DECLFILENAME -Wno-UNUSEDPARAM \
		$(VERILATOR_SIMILARNAME) \
		-Icores/fes-zx81/rtl -Icores/fes-zx81/expansions \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-bus-$$name" \
		cores/fes-zx81/sim/expansion_bus_harness.v \
		cores/fes-zx81/expansions/$$cart.v cores/fes-common/rtl/ay/zonx_ay.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_expansion_socket.v cores/fes-zx81/rtl/zx81_dpram.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/bus_tb.cpp" || exit $$?; \
		build/sim/fes-zx81-bus-$$name/Vexpansion_bus_harness $$name || exit $$?; \
	done

# These benches boot ZX81 BASIC from the user-supplied edition 3 ROM. No ROM
# bytes are committed; set FES_ZX81_ROM to the 8 KiB image, or the targets skip.
.PHONY: zx81-rom-hex sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save
ZX81_ROM_HEX := $(CURDIR)/build/sim/zx81-rom/zx81.hex
sim-fes-zx81-expansion: sim-fes-zx81-bus
ifneq ($(strip $(FES_ZX81_ROM)),)
zx81-rom-hex:
	$(PYTHON) scripts/zx81_rom.py --rom "$(FES_ZX81_ROM)" --hex "$(ZX81_ROM_HEX)"

sim-fes-zx81-expansion: zx81-rom-hex
	$(require_local_sim)
	@for cart in 0 1; do \
		mkdir -p build/sim/fes-zx81-expansion-$$cart; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module expansion_machine -Wall \
		-GCART_PRESENT=$$cart -GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_SIMILARNAME) $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/rtl -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-expansion-$$cart" \
		cores/fes-zx81/sim/expansion_machine.v \
		cores/fes-zx81/expansions/ram16k.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v cores/fes-zx81/rtl/zx81_expansion_socket.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/expansion_tb.cpp" || exit $$?; \
		if [ $$cart = 0 ]; then ramtop=0x4400; else ramtop=0x8000; fi; \
		build/sim/fes-zx81-expansion-$$cart/Vexpansion_machine $$ramtop || exit $$?; \
	done

sim-fes-zx81-rom: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-rom
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module rom_init_window -Wall \
		-GROM_INIT='"$(ZX81_ROM_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-PINCONNECTEMPTY \
		-Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-rom" \
		cores/fes-zx81/sim/rom_init_window.v \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/rom_init_tb.cpp"
	@build/sim/fes-zx81-rom/Vrom_init_window "$(ZX81_ROM_HEX)"

sim-fes-zx81-machine: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-machine" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/machine_tb.cpp"
	@build/sim/fes-zx81-machine/Vzx81_machine

sim-fes-zx81-save: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-save
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-save" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/save_tb.cpp"
	@build/sim/fes-zx81-save/Vzx81_machine
else
sim-fes-zx81-expansion sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save:
	@echo "SKIP $@: set FES_ZX81_ROM to the ZX81 edition 3 BASIC ROM"
endif

# The open diagnostic firmware (cores/fes-zx81/diagnostic/firmware.py) needs
# no ROM. It runs through the ROM port, the machine with LOAD and SAVE, and
# the expansion edge with the vacant 1 KiB and the 16 KiB pack.
ZX81_DIAGNOSTIC := build/diagnostics/fes-zx81
ZX81_DIAGNOSTIC_HEX := $(CURDIR)/$(ZX81_DIAGNOSTIC)/firmware.hex
.PHONY: zx81-diagnostic sim-fes-zx81-diagnostic
zx81-diagnostic:
	$(PYTHON) cores/fes-zx81/diagnostic/firmware.py --output-dir $(ZX81_DIAGNOSTIC)

sim-fes-zx81-diagnostic: zx81-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-diagnostic-rom build/sim/fes-zx81-diagnostic
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module rom_init_window -Wall \
		-GROM_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-PINCONNECTEMPTY \
		-Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic-rom" \
		cores/fes-zx81/sim/rom_init_window.v \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/rom_init_tb.cpp"
	@build/sim/fes-zx81-diagnostic-rom/Vrom_init_window "$(ZX81_DIAGNOSTIC_HEX)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/diagnostic_tb.cpp"
	@build/sim/fes-zx81-diagnostic/Vzx81_machine "$(ZX81_DIAGNOSTIC_HEX)" 0x8000
	@for cart in 0 1; do \
		mkdir -p build/sim/fes-zx81-diagnostic-expansion-$$cart; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module expansion_machine -Wall \
		-GCART_PRESENT=$$cart -GFIRMWARE_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		-CFLAGS -DDIAGNOSTIC_EXPANSION \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_SIMILARNAME) $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/rtl -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic-expansion-$$cart" \
		cores/fes-zx81/sim/expansion_machine.v \
		cores/fes-zx81/expansions/ram16k.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v cores/fes-zx81/rtl/zx81_expansion_socket.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/diagnostic_tb.cpp" || exit $$?; \
		if [ $$cart = 0 ]; then ramtop=0x4400; else ramtop=0x8000; fi; \
		build/sim/fes-zx81-diagnostic-expansion-$$cart/Vexpansion_machine "$(ZX81_DIAGNOSTIC_HEX)" $$ramtop || exit $$?; \
	done

.PHONY: sim-fes-machine-model
sim-fes-machine-model:
	$(require_local_sim)
	@mkdir -p build/sim/fes-machine-model
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing -Wall $(VERILATOR_PROCASSINIT) \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-machine-model" \
		--top-module machine_model_tb cores/fes-common/rtl/fes_machine_model.sv \
		cores/fes-common/sim/machine_model_tb.sv
	@build/sim/fes-machine-model/Vmachine_model_tb

.PHONY: sim-fes-zx81-variants
sim-fes-zx81-variants:
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-variants
	@# The same probe for both ROMs: the ZX81's at 0, the ZX80's 4 KiB at 8192.
	@{ cat cores/fes-zx81/sim/variant_probe.hex; echo '@2000'; \
		sed -n 1,4096p cores/fes-zx81/sim/variant_probe.hex; } > build/sim/fes-zx81-variants/probe.hex
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GEXTERNAL_RAM=1 \
		-GFIRMWARE_INIT='"$(CURDIR)/build/sim/fes-zx81-variants/probe.hex"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-variants" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/variant_tb.cpp"
	@for model in zx81 zx80 ts1000 ts1500; do \
		build/sim/fes-zx81-variants/Vzx81_machine $$model || exit $$?; \
	done
	@mkdir -p build/sim/fes-zx81-variant-zx80-load
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GEXTERNAL_RAM=1 \
		-GFIRMWARE_INIT='"$(CURDIR)/cores/fes-zx81/sim/zx80_load_probe.hex"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-variant-zx80-load" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/tape_load_tb.cpp"
	@build/sim/fes-zx81-variant-zx80-load/Vzx81_machine

.PHONY: zx81-openrom sim-fes-zx81-openrom
zx81-openrom:
	@$(PYTHON) scripts/build_zx81_openrom.py

# The open ROM on the real machine RTL. One build, three machines:
# 1k, the stock ZX81; 16k, with 16 KiB; ts1000, the 2 KiB NTSC TS1000. Each
# runs the full check. Tapes made by other tools (the FogCast starter shelf,
# when this checkout has it) then load on 1 KiB and 16 KiB.
ZX81_TAPES ?= $(CURDIR)/../FogCast/internal/zx81tapes/assets
# Keep objects built with the former size policy out of the speed build.
ZX81_OPENROM_SIM_DIR := build/sim/fes-zx81-openrom-cxx-o3
sim-fes-zx81-openrom: zx81-openrom
	$(require_local_sim)
	@mkdir -p $(ZX81_OPENROM_SIM_DIR)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O3 -MAKEFLAGS 'OPT_FAST=-O3 OPT_GLOBAL=-O3' --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-GEXTERNAL_RAM=1 '-GFIRMWARE_INIT="$(CURDIR)/build/zx81-openrom/zx81-openrom.hex"' \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/$(ZX81_OPENROM_SIM_DIR)" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/openrom_tb.cpp"
	@for machine in 1k 16k ts1000; do \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine $$machine new-boundary "$(CURDIR)/build/zx81-openrom/zx81-openrom.sym" || exit 1; \
	done
	@for machine in 1k ts1000; do \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine $$machine sysvar-code || exit 1; \
	done
	@$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 1k check & one=$$!; \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine ts1000 check & ntsc=$$!; \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 16k check; sixteen=$$?; \
		wait $$one; one=$$?; wait $$ntsc; ntsc=$$?; \
		test $$one = 0 && test $$ntsc = 0 && test $$sixteen = 0
	@if [ -f "$(ZX81_TAPES)/guess-number.p" ]; then \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 1k load "$(ZX81_TAPES)/guess-number.p" && \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 16k load "$(ZX81_TAPES)/aritm.p"; \
	else echo "SKIP tape loads: no FogCast starter tapes at $(ZX81_TAPES)"; fi

.PHONY: zx80-openrom sim-fes-zx80-openrom
zx80-openrom:
	@python3 scripts/build_zx81_openrom.py --model zx80

# The open ZX80 ROM on the ZX80 machine RTL (16 KiB): each script recorded
# with Sinclair's ROM (openrom-zx80/dev/ref) must leave the same program,
# variables, edit line and screen. The checked-in prog3.o LOAD fixture also
# exercises the machine's $0207 trap and is compared against regress.expected.
sim-fes-zx80-openrom: zx80-openrom
	$(require_local_sim)
	@VERILATOR="$(VERILATOR)" cores/fes-zx81/openrom-zx80/dev/build_probe.sh "$(CURDIR)/build/zx80-openrom/zx80-openrom.hex" \
		"$(CURDIR)/build/sim/fes-zx80-openrom" >/dev/null
	@python3 cores/fes-zx81/openrom-zx80/dev/rtl_compare.py build/sim/fes-zx80-openrom/Vzx81_machine

# The open ROM checks take two hours: they run when a ZX81 change lands on main
# (scripts/long_simulations.py), not here.
sim-fes-zx81: sim-fes-machine-model sim-fes-zx81-diagnostic sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-expansion sim-fes-display-plane sim-fes-zx81-session sim-fes-zx81-variants sim-fes-zx81-save
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_video_720p -Wall \
		-Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-UNUSEDPARAM \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-video" \
		cores/fes-zx81/rtl/zx81_video_720p.v \
		"$(CURDIR)/cores/fes-zx81/sim/video_tb.cpp"
	@build/sim/fes-zx81-video/Vzx81_video_720p

.PHONY: sim-fes-zx81-session
sim-fes-zx81-session:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_zx81_session.py --verilator "$(VERILATOR)"

.PHONY: coleco-diagnostic coleco-sprite-diagnostic
.PHONY: sim-fes-coleco-quartus
sim-fes-coleco-quartus:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_coleco_quartus.py

coleco-diagnostic:
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py \
		--output build/diagnostics/fes-coleco/graphics-i.rom \
		--preview build/diagnostics/fes-coleco/graphics-i.ppm
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py --pad-to 16384 \
		--output build/diagnostics/fes-coleco/graphics-i-16k.rom
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py --interactive \
		--output build/diagnostics/fes-coleco/input.rom \
		--preview build/diagnostics/fes-coleco/input.ppm
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py --interactive --pad-to 16384 \
		--output build/diagnostics/fes-coleco/input-16k.rom
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py --controllers \
		--output build/diagnostics/fes-coleco/controller.rom \
		--preview build/diagnostics/fes-coleco/controller.ppm
	$(PYTHON) cores/fes-coleco/diagnostic/generate.py --controllers --pad-to 16384 \
		--output build/diagnostics/fes-coleco/controller-16k.rom

.PHONY: coleco-vdp-diagnostic sim-fes-coleco-vdp-io sim-fes-coleco-vdp-io-oss sim-fes-coleco-graphics sim-fes-coleco-graphics-oss
sim-fes-coleco-graphics sim-fes-coleco-graphics-oss:
	$(require_local_sim)
	@mkdir -p build/sim/$@
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_vdp -Wall \
		$(if $(filter %-oss,$@),-DFES_COLECO_OSS=1,) \
		-Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-UNUSEDPARAM \
		--Mdir "$(CURDIR)/build/sim/$@" \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		"$(CURDIR)/cores/fes-coleco/sim/graphics_tb.cpp"
	@build/sim/$@/Vcoleco_vdp

.PHONY: sim-fes-tms9918-timing
sim-fes-tms9918-timing:
	$(require_local_sim)
	@mkdir -p build/sim/$@
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module raster_ce_tb -Wall \
		--Mdir "$(CURDIR)/build/sim/$@" \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-coleco/sim/raster_ce_tb.sv \
		"$(CURDIR)/cores/fes-coleco/sim/raster_ce_tb.cpp"
	@build/sim/$@/Vraster_ce_tb

coleco-sprite-diagnostic:
	$(PYTHON) cores/fes-coleco/diagnostic/sprite_io.py \
		--output build/diagnostics/fes-coleco/sprites.rom \
		--preview build/diagnostics/fes-coleco/sprites.ppm
	$(PYTHON) cores/fes-coleco/diagnostic/sprite_io.py --pad-to 16384 \
		--output build/diagnostics/fes-coleco/sprites-16k.rom

coleco-vdp-diagnostic: coleco-sprite-diagnostic
	$(PYTHON) cores/fes-coleco/diagnostic/vdp_io.py --output build/diagnostics/fes-coleco/vdp-io.rom \
		--preview build/diagnostics/fes-coleco/vdp-io.ppm
	$(PYTHON) cores/fes-coleco/diagnostic/vdp_io.py --pad-to 16384 --output build/diagnostics/fes-coleco/vdp-io-16k.rom

sim-fes-coleco-vdp-io sim-fes-coleco-vdp-io-oss: coleco-vdp-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/$@
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_machine -Wall \
		$(if $(filter %-oss,$@),-DFES_COLECO_OSS=1 -CFLAGS "-DFES_COLECO_OSS=1") \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/$@" \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-common/rtl/fes_audio_i2s.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/vdp_machine_tb.cpp"
	@build/sim/$@/Vcoleco_machine build/diagnostics/fes-coleco/vdp-io.rom \
		build/diagnostics/fes-coleco/vdp-io-16k.rom

# The coherent output check is consumed by Coleco, SG-1000 and SMS.
.PHONY: sim-fes-audio-output
sim-fes-audio-output:
	$(require_local_sim)
	@mkdir -p build/sim/fes-audio-output
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_audio_output -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-audio-output" \
		cores/fes-common/rtl/fes_audio_output.v cores/fes-common/rtl/fes_audio_i2s.v \
		"$(CURDIR)/cores/fes-coleco/sim/audio_output_tb.cpp"
	@build/sim/fes-audio-output/Vfes_audio_output

# Each board case is a separate CI shard. The shared output prerequisite runs
# before the Coleco PSG check.
.PHONY: sim-fes-coleco-audio
sim-fes-coleco-audio: sim-fes-audio-output
	$(require_local_sim)
	@mkdir -p build/sim/fes-psg
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_sn76489 -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-psg" cores/fes-common/rtl/fes_sn76489.sv \
		"$(CURDIR)/cores/fes-coleco/sim/psg_tb.cpp"
	@build/sim/fes-psg/Vfes_sn76489

# Each board case is a separate CI shard. The shared build prerequisite runs
# once per lane in a Make invocation; diagnostics finish before their readers.
COLECO_BOARD_CASES := graphics stream interactive controllers vdp-io sprites
COLECO_BOARD_TARGETS := $(addprefix sim-fes-coleco-board-,$(COLECO_BOARD_CASES))
.PHONY: sim-fes-coleco-unit sim-fes-coleco-unit-oss sim-fes-coleco-board-build sim-fes-coleco-board-build-oss $(COLECO_BOARD_TARGETS) $(addsuffix -oss,$(COLECO_BOARD_TARGETS))
sim-fes-coleco: sim-fes-coleco-unit $(COLECO_BOARD_TARGETS) sim-fes-coleco-oss
sim-fes-coleco-oss: sim-fes-coleco-unit-oss $(addsuffix -oss,$(COLECO_BOARD_TARGETS)) sim-fes-coleco-expansion sim-fes-coleco-diagnostic sim-fes-coleco-sgm-socket sim-fes-coleco-sgm-shell-ram sim-fes-coleco-sgm-ay sim-fes-coleco-sgm-module sim-fes-coleco-sgm-audio sim-fes-coleco-sgm-probe

.PHONY: sim-fes-coleco-sgm-socket
sim-fes-coleco-megacart:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-megacart
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_megacart_rom -Wall \
		-Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHEXPAND \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-megacart" \
		cores/fes-coleco/rtl/coleco_megacart_rom.v \
		"$(CURDIR)/cores/fes-coleco/sim/megacart_tb.cpp"
	@build/sim/fes-coleco-megacart/Vcoleco_megacart_rom
	@$(MAKE) sim-fes-coleco-megacart-machine

.PHONY: sim-fes-coleco-megacart

.PHONY: sim-fes-coleco-megacart-machine
sim-fes-coleco-megacart-machine:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-megacart-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sgm_shell_machine -Wall \
		-DFES_COLECO_OSS=1 -DFES_COLECO_EXPANSION_V2_DEV=1 \
		-DFES_COLECO_MEGACART_LINK=1 -DSGM_INTEGRATED=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/rtl -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-megacart-machine" \
		cores/fes-coleco/sim/sgm_shell_machine.sv \
		cores/fes-coleco/rtl/coleco_expansion_socket_v2.v \
		cores/fes-coleco/rtl/coleco_expansion_ram.v \
		cores/fes-coleco/rtl/coleco_audio_mix.v \
		cores/fes-coleco/expansions/sgm.v \
		cores/fes-coleco/expansions/sgm_control.v \
		cores/fes-coleco/expansions/sgm_ay.v \
		cores/fes-coleco/rtl/coleco_megacart_rom.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/megacart_machine_tb.cpp"
	@build/sim/fes-coleco-megacart-machine/Vsgm_shell_machine

sim-fes-coleco-sgm-socket:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-socket
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_expansion_socket_v2 -Wall \
		-Wno-UNUSEDSIGNAL -Icores/fes-coleco/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-socket" \
		cores/fes-coleco/rtl/coleco_expansion_socket_v2.v \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_socket_tb.cpp"
	@build/sim/fes-coleco-sgm-socket/Vcoleco_expansion_socket_v2

.PHONY: sim-fes-coleco-sgm-shell-ram
sim-fes-coleco-sgm-shell-ram:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-shell-ram
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sgm_shell_machine -Wall \
		-DFES_COLECO_OSS=1 -DFES_COLECO_EXPANSION_V2_DEV=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/rtl -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-shell-ram" \
		cores/fes-coleco/sim/sgm_shell_machine.sv \
		cores/fes-coleco/rtl/coleco_expansion_socket_v2.v \
		cores/fes-coleco/rtl/coleco_expansion_ram.v \
		cores/fes-coleco/rtl/coleco_audio_mix.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_shell_ram_tb.cpp"
	@build/sim/fes-coleco-sgm-shell-ram/Vsgm_shell_machine

.PHONY: sim-fes-coleco-sgm-ay
sim-fes-coleco-sgm-ay:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-ay
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sgm_ay -Wall \
		-Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHTRUNC \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-ay" \
		cores/fes-coleco/expansions/sgm_ay.v \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_ay_tb.cpp"
	@build/sim/fes-coleco-sgm-ay/Vsgm_ay

.PHONY: sim-fes-coleco-sgm-module sim-fes-coleco-sgm-audio
sim-fes-coleco-sgm-module:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-module
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module cart -Wall \
		-Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHTRUNC \
		-Icores/fes-coleco/rtl --Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-module" \
		cores/fes-coleco/expansions/sgm.v cores/fes-coleco/expansions/sgm_control.v \
		cores/fes-coleco/expansions/sgm_ay.v \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_module_tb.cpp"
	@build/sim/fes-coleco-sgm-module/Vcart

sim-fes-coleco-sgm-audio:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-audio
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sgm_audio_path -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-audio" \
		cores/fes-coleco/sim/sgm_audio_path.sv \
		cores/fes-coleco/rtl/coleco_audio_mix.v \
		cores/fes-common/rtl/fes_audio_output.v cores/fes-common/rtl/fes_audio_i2s.v \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_audio_tb.cpp"
	@build/sim/fes-coleco-sgm-audio/Vsgm_audio_path

$(COLECO_BOARD_TARGETS): sim-fes-coleco-board-build
$(addsuffix -oss,$(COLECO_BOARD_TARGETS)): sim-fes-coleco-board-build-oss

sim-fes-coleco-unit: sim-fes-z80-timing sim-fes-tms9918-timing sim-fes-coleco-audio sim-fes-coleco-graphics sim-fes-coleco-stream sim-fes-coleco-vdp-io
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-gp
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_gp -Wall \
		-Wno-PINCONNECTEMPTY \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-gp" \
		cores/fes-common/rtl/fes_computer_gp.v cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-coleco/sim/gp_tb.cpp"
	@build/sim/fes-coleco-gp/Vfes_computer_gp
	@mkdir -p build/sim/fes-coleco-vdp
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_vdp -Wall \
		-Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-UNUSEDPARAM \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-vdp" \
		cores/fes-common/rtl/coleco_vdp.sv \
		"$(CURDIR)/cores/fes-coleco/sim/vdp_tb.cpp"
	@build/sim/fes-coleco-vdp/Vcoleco_vdp
	@mkdir -p build/sim/fes-coleco-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-machine" \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-common/rtl/fes_audio_i2s.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/machine_tb.cpp"
	@build/sim/fes-coleco-machine/Vcoleco_machine
	@mkdir -p build/sim/fes-coleco-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_video_720p -Wall \
		-Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-UNUSEDPARAM \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-video" \
		cores/fes-common/rtl/coleco_video_dpram.v cores/fes-common/rtl/coleco_video_720p.v \
		"$(CURDIR)/cores/fes-coleco/sim/video_tb.cpp"
	@build/sim/fes-coleco-video/Vcoleco_video_720p

.PHONY: sim-fes-coleco-expansion
sim-fes-coleco-expansion:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-expansion
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_machine -Wall \
		-DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-expansion" \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/expansion_tb.cpp"
	@build/sim/fes-coleco-expansion/Vcoleco_machine

.PHONY: sim-fes-coleco-diagnostic
sim-fes-coleco-diagnostic:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-diagnostic
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module cart -Wall \
		-Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-UNUSEDPARAM \
		-Icores/fes-coleco/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-diagnostic" \
		cores/fes-coleco/expansions/diagnostic.v \
		"$(CURDIR)/cores/fes-coleco/sim/diagnostic_tb.cpp"
	@build/sim/fes-coleco-diagnostic/Vcart
	@$(MAKE) sim-fes-coleco-diagnostic-machine

.PHONY: sim-fes-coleco-diagnostic-machine
sim-fes-coleco-diagnostic-machine:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-diagnostic-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module diagnostic_machine -Wall \
		-DFES_COLECO_OSS=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/rtl -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-diagnostic-machine" \
		cores/fes-coleco/sim/diagnostic_machine.sv \
		cores/fes-coleco/rtl/coleco_expansion_socket.v \
		cores/fes-coleco/expansions/diagnostic.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/diagnostic_machine_tb.cpp"
	@build/sim/fes-coleco-diagnostic-machine/Vdiagnostic_machine

.PHONY: sim-fes-coleco-sgm-integrated
sim-fes-coleco-sgm-integrated:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-sgm-integrated
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sgm_shell_machine -Wall \
		-DFES_COLECO_OSS=1 -DFES_COLECO_EXPANSION_V2_DEV=1 \
		-DSGM_INTEGRATED=1 -CFLAGS "-DSGM_INTEGRATED=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/rtl -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-sgm-integrated" \
		cores/fes-coleco/sim/sgm_shell_machine.sv \
		cores/fes-coleco/rtl/coleco_expansion_socket_v2.v \
		cores/fes-coleco/rtl/coleco_expansion_ram.v \
		cores/fes-coleco/rtl/coleco_audio_mix.v \
		cores/fes-coleco/expansions/sgm.v \
		cores/fes-coleco/expansions/sgm_control.v \
		cores/fes-coleco/expansions/sgm_ay.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/sgm_shell_ram_tb.cpp"
	@build/sim/fes-coleco-sgm-integrated/Vsgm_shell_machine

.PHONY: sim-fes-coleco-sgm-probe
sim-fes-coleco-sgm-probe: sim-fes-coleco-sgm-integrated
	@mkdir -p build/diagnostics/fes-coleco
	$(PYTHON) cores/fes-coleco/diagnostic/sgm_probe.py --output build/diagnostics/fes-coleco/sgm-probe.rom
	@build/sim/fes-coleco-sgm-integrated/Vsgm_shell_machine build/diagnostics/fes-coleco/sgm-probe.rom

sim-fes-coleco-board-build:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-board
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module top -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) --public-flat-rw \
		-Icores/fes-common/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-board" \
		cores/fes-coleco/sim/board_models.v cores/fes-coleco/rtl/top.v \
		cores/fes-common/rtl/fes_application_gp.v cores/fes-coleco/rtl/coleco_application_gp.v cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-common/rtl/fes_audio_i2s.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_video_dpram.v \
		cores/fes-common/rtl/coleco_video_720p.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/board_tb.cpp"

sim-fes-coleco-unit-oss: sim-fes-z80-timing sim-fes-coleco-graphics-oss sim-fes-coleco-stream-oss sim-fes-coleco-vdp-io-oss
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-gp-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_gp -Wall \
		-Wno-PINCONNECTEMPTY -DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_COLECO_OSS=1" \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-gp-oss" \
		cores/fes-common/rtl/fes_computer_gp.v cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-coleco/sim/gp_tb.cpp"
	@build/sim/fes-coleco-gp-oss/Vfes_computer_gp
	@mkdir -p build/sim/fes-coleco-vdp-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_vdp -Wall \
		-DFES_COLECO_OSS=1 -Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-UNUSEDPARAM \
		-CFLAGS "-DFES_COLECO_OSS=1" \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-vdp-oss" \
		cores/fes-common/rtl/coleco_vdp.sv cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		"$(CURDIR)/cores/fes-coleco/sim/vdp_tb.cpp"
	@build/sim/fes-coleco-vdp-oss/Vcoleco_vdp
	@mkdir -p build/sim/fes-coleco-machine-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_machine -Wall \
		-DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-machine-oss" \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-common/rtl/fes_audio_i2s.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/machine_tb.cpp"
	@build/sim/fes-coleco-machine-oss/Vcoleco_machine

sim-fes-coleco-board-build-oss:
	$(require_local_sim)
	@mkdir -p build/sim/fes-coleco-board-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module top -Wall \
		-DFES_COLECO_OSS=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) --public-flat-rw \
		-Icores/fes-common/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-coleco-board-oss" \
		cores/fes-coleco/sim/board_models.v cores/fes-coleco/rtl/top.v \
		cores/fes-common/rtl/fes_application_gp.v cores/fes-coleco/rtl/coleco_application_gp.v cores/fes-common/rtl/coleco_dpram.v \
		cores/fes-common/rtl/coleco_video_dpram.v \
		cores/fes-common/rtl/fes_sn76489.sv cores/fes-common/rtl/fes_audio_i2s.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-coleco/rtl/coleco_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_video_720p.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-coleco/sim/board_tb.cpp"

sim-fes-coleco-board-graphics sim-fes-coleco-board-graphics-oss: coleco-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop build/diagnostics/fes-coleco/graphics-i.rom \
		build/diagnostics/fes-coleco/graphics-i-16k.rom build/diagnostics/fes-coleco/graphics-i.rom

sim-fes-coleco-board-stream sim-fes-coleco-board-stream-oss: coleco-stream-diagnostic coleco-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop build/diagnostics/fes-coleco/stream-32k.rom \
		build/diagnostics/fes-coleco/stream-24k.rom build/diagnostics/fes-coleco/stream-odd.rom build/diagnostics/fes-coleco/graphics-i.rom

sim-fes-coleco-board-interactive sim-fes-coleco-board-interactive-oss: coleco-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop --interactive build/diagnostics/fes-coleco/input.rom \
		build/diagnostics/fes-coleco/input-16k.rom build/diagnostics/fes-coleco/input.rom

sim-fes-coleco-board-controllers sim-fes-coleco-board-controllers-oss: coleco-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop --controllers build/diagnostics/fes-coleco/controller.rom \
		build/diagnostics/fes-coleco/controller-16k.rom build/diagnostics/fes-coleco/controller.rom

sim-fes-coleco-board-vdp-io sim-fes-coleco-board-vdp-io-oss: coleco-vdp-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop --vdp-io build/diagnostics/fes-coleco/vdp-io.rom \
		build/diagnostics/fes-coleco/vdp-io-16k.rom build/diagnostics/fes-coleco/vdp-io.rom

sim-fes-coleco-board-sprites sim-fes-coleco-board-sprites-oss: coleco-sprite-diagnostic
	@build/sim/fes-coleco-board$(if $(filter %-oss,$@),-oss)/Vtop --sprites build/diagnostics/fes-coleco/sprites.rom \
		build/diagnostics/fes-coleco/sprites-16k.rom build/diagnostics/fes-coleco/sprites.rom

build-fes-zx81-quartus:
	$(PYTHON) scripts/build_fes_zx81_quartus.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-zx81:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_zx81_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)$(if $(filter 1,$(BEST_FMAX)), --best-fmax$(if $(strip $(GPU_DEVICES)), --gpu-devices "$(GPU_DEVICES)",),)

build-fes-coleco-quartus:
	$(PYTHON) scripts/build_fes_coleco.py --root "$(CURDIR)"

build-fes-coleco:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_coleco_socket_v2.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: sg1000-diagnostic
APPLE2_DIAGNOSTIC := build/diagnostics/fes-apple2
APPLE2_VERILATOR_FLAGS := -Wall -Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHEXPAND \
	-Wno-WIDTHTRUNC -Wno-CASEX -Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM \
	-Wno-CASEINCOMPLETE -Wno-CASEOVERLAP -Wno-SYNCASYNCNET \
	-Icores/fes-apple2/rtl -Icores/fes-common/generated
APPLE2_RTL := cores/fes-apple2/rtl/apple2_machine.sv cores/fes-apple2/rtl/apple2_ram.v \
	cores/fes-apple2/rtl/apple2_rom.v cores/fes-apple2/rtl/apple2_video.v \
	cores/fes-apple2/rtl/apple2_disk2_card.v cores/fes-apple2/rtl/apple2_disk2_drive.v \
	cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v

.PHONY: apple2-diagnostic sim-fes-apple2 sim-fes-apple2-mailbox sim-fes-apple2-machine sim-fes-apple2-board sim-fes-apple2-cpu
apple2-diagnostic:
	@mkdir -p $(APPLE2_DIAGNOSTIC)
	$(PYTHON) cores/fes-apple2/diagnostic/font.py --verilog $(APPLE2_DIAGNOSTIC)/font.vh
	@cmp -s $(APPLE2_DIAGNOSTIC)/font.vh cores/fes-apple2/rtl/apple2_font.vh || \
		{ echo 'cores/fes-apple2/rtl/apple2_font.vh is stale; regenerate it with diagnostic/font.py' >&2; exit 1; }
	$(PYTHON) cores/fes-apple2/diagnostic/probe_card.py --verilog $(APPLE2_DIAGNOSTIC)/probe_rom.vh
	@cmp -s $(APPLE2_DIAGNOSTIC)/probe_rom.vh cores/fes-apple2/expansions/probe_rom.vh || \
		{ echo 'cores/fes-apple2/expansions/probe_rom.vh is stale; regenerate it with diagnostic/probe_card.py' >&2; exit 1; }
	$(PYTHON) cores/fes-apple2/diagnostic/firmware.py --output-dir $(APPLE2_DIAGNOSTIC)
	$(PYTHON) cores/fes-apple2/diagnostic/render.py --output-dir $(APPLE2_DIAGNOSTIC)

sim-fes-apple2: sim-fes-apple2-mailbox sim-fes-apple2-machine sim-fes-apple2-board sim-fes-apple2-cpu

sim-fes-apple2-cpu:
	$(require_local_sim)
	@mkdir -p build/sim/fes-apple2-cpu/run
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module apple2_cpu_sim_top $(APPLE2_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-apple2-cpu" \
		cores/fes-apple2/sim/cpu_sim_top.sv $(APPLE2_RTL) \
		"$(CURDIR)/cores/fes-apple2/sim/cpu_tb.cpp"
	@cd build/sim/fes-apple2-cpu/run && ../Vapple2_cpu_sim_top

sim-fes-apple2-mailbox:
	$(require_local_sim)
	@mkdir -p build/sim/fes-computer-mailbox-input build/sim/fes-computer-mailbox-media
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_KEYBOARD=1\'b1 -GENABLE_PORTS=1\'b1 -GENABLE_AUDIO=1\'b1 \
		--Mdir "$(CURDIR)/build/sim/fes-computer-mailbox-input" \
		cores/fes-common/rtl/fes_computer_mailbox.v "$(CURDIR)/cores/fes-common/sim/computer_mailbox_tb.cpp"
	@build/sim/fes-computer-mailbox-input/Vfes_computer_mailbox cores/fes-common/generated/computer-exchanges.json 0
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_APPLE2_FLOPPY=1\'b1 -GUNIT0_MIN=1 -GUNIT0_MAX=1030 \
		--Mdir "$(CURDIR)/build/sim/fes-computer-mailbox-media" \
		cores/fes-common/rtl/fes_computer_mailbox.v "$(CURDIR)/cores/fes-common/sim/computer_mailbox_tb.cpp"
	@build/sim/fes-computer-mailbox-media/Vfes_computer_mailbox cores/fes-common/generated/computer-exchanges.json 1

sim-fes-core-mailbox:
	$(require_local_sim)
	@mkdir -p build/sim/fes-core-mailbox-cart-disk build/sim/fes-core-mailbox-menu
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_core_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_AUDIO=1\'b1 -GENABLE_GAMEPAD=1\'b1 -GENABLE_KEYPAD=1\'b1 \
		-GENABLE_KEYBOARD=1\'b1 -GENABLE_POINTER=1\'b1 -GENABLE_ROM_LOAD=1\'b1 -GENABLE_REMOVABLE=1\'b1 \
		-GROM_LOAD_UNIT_MASK=8\'h01 -GREMOVABLE_UNIT_MASK=8\'h02 -GWRITABLE_UNIT_MASK=8\'h02 \
		-GUNIT0_MIN=4 -GUNIT0_MAX=64 -GUNIT1_MIN=4 -GUNIT1_MAX=64 \
		-GVIDEO_WIDTH=16\'d320 -GVIDEO_HEIGHT=16\'d240 -GVIDEO_ASPECT_NUM=16\'d4 -GVIDEO_ASPECT_DEN=16\'d3 -GVIDEO_REFRESH_MHZ=60000 \
		--Mdir "$(CURDIR)/build/sim/fes-core-mailbox-cart-disk" \
		cores/fes-common/rtl/fes_core_mailbox.v "$(CURDIR)/cores/fes-common/sim/core_mailbox_tb.cpp"
	@build/sim/fes-core-mailbox-cart-disk/Vfes_core_mailbox cores/fes-common/generated/core-v2-exchanges.json 0
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_core_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_OVERLAY=1\'b1 -GENABLE_BLITTER=1\'b1 \
		-GENABLE_AUDIO=1\'b1 -GENABLE_HOST_AUDIO=1\'b1 \
		-GVIDEO_WIDTH=16\'d1280 -GVIDEO_HEIGHT=16\'d720 -GVIDEO_ASPECT_NUM=16\'d16 -GVIDEO_ASPECT_DEN=16\'d9 -GVIDEO_REFRESH_MHZ=60000 \
		--Mdir "$(CURDIR)/build/sim/fes-core-mailbox-menu" \
		cores/fes-common/rtl/fes_core_mailbox.v "$(CURDIR)/cores/fes-common/sim/core_mailbox_tb.cpp"
	@build/sim/fes-core-mailbox-menu/Vfes_core_mailbox cores/fes-common/generated/core-v2-exchanges.json 1
	@mkdir -p build/sim/fes-core-mailbox-primitives build/sim/fes-core-mailbox-primitives-aux
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_core_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_OVERLAY=1\'b1 -GENABLE_BLITTER=1\'b1 -GENABLE_HPS_DDR=1\'b1 \
		-GENABLE_AUDIO=1\'b1 -GENABLE_HOST_AUDIO=1\'b1 -GENABLE_GAMEPAD=1\'b1 -GENABLE_KEYPAD=1\'b1 \
		-GENABLE_KEYBOARD=1\'b1 -GENABLE_POINTER=1\'b1 -GENABLE_ROM_LOAD=1\'b1 -GENABLE_REMOVABLE=1\'b1 \
		-GENABLE_BLOCK=1\'b1 -GENABLE_PERSIST=1\'b1 -GENABLE_WALL_CLOCK=1\'b1 \
		-GROM_LOAD_UNIT_MASK=8\'h01 -GREMOVABLE_UNIT_MASK=8\'h02 -GWRITABLE_UNIT_MASK=8\'h02 \
		-GKEYBOARD_MODE=16\'d3 \
		--Mdir "$(CURDIR)/build/sim/fes-core-mailbox-primitives" \
		cores/fes-common/rtl/fes_core_mailbox.v "$(CURDIR)/cores/fes-common/sim/core_mailbox_primitives_tb.cpp"
	@build/sim/fes-core-mailbox-primitives/Vfes_core_mailbox direct-kbd 3
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_core_mailbox -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated -GENABLE_OVERLAY=1\'b1 -GENABLE_BLITTER=1\'b1 -GENABLE_HPS_DDR=1\'b1 \
		-GENABLE_AUDIO=1\'b1 -GENABLE_HOST_AUDIO=1\'b1 -GENABLE_GAMEPAD=1\'b1 -GENABLE_KEYPAD=1\'b1 \
		-GENABLE_KEYBOARD=1\'b1 -GENABLE_POINTER=1\'b1 -GENABLE_ROM_LOAD=1\'b1 -GENABLE_REMOVABLE=1\'b1 \
		-GENABLE_BLOCK=1\'b1 -GENABLE_PERSIST=1\'b1 -GENABLE_WALL_CLOCK=1\'b1 \
		-GROM_LOAD_UNIT_MASK=8\'h01 -GREMOVABLE_UNIT_MASK=8\'h02 -GWRITABLE_UNIT_MASK=8\'h02 \
		-GKEYBOARD_MODE=16\'d2 -GAUX_KEYBOARD_EVENTS=1\'b1 \
		--Mdir "$(CURDIR)/build/sim/fes-core-mailbox-primitives-aux" \
		cores/fes-common/rtl/fes_core_mailbox.v "$(CURDIR)/cores/fes-common/sim/core_mailbox_primitives_tb.cpp"
	@build/sim/fes-core-mailbox-primitives-aux/Vfes_core_mailbox aux-kbd 2

sim-fes-de25-core-pilot:
	$(require_local_sim)
	@mkdir -p build/sim/fes-de25-core-pilot/generated
	@python3 -c 'import pathlib, sys; sys.path.insert(0, "."); from boards.de25nano.machine import transport; src = pathlib.Path("boards/de25nano/zx81-hps/fes_de25_computer.v").read_bytes(); out, _ = transport.transport(src); pathlib.Path("build/sim/fes-de25-core-pilot/fes_de25_computer_transport.v").write_bytes(out)'
	@cp boards/de25nano/zx81-hps/generated/fes_de25_computer.vh build/sim/fes-de25-core-pilot/generated/
	@cp boards/de25nano/scanout/generated/fes_de25_scanout.vh build/sim/fes-de25-core-pilot/generated/
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_de25_core_pilot_standard -Wall -Wno-DECLFILENAME -Wno-UNUSED -Wno-PINCONNECTEMPTY -Wno-SYNCASYNCNET \
		-GBUILD_ID=128\'h0123456789abcdef0011223344556677 \
		-Ibuild/sim/fes-de25-core-pilot \
		-Icores/fes-common/generated \
		-Iboards/de25nano/scanout \
		--Mdir "$(CURDIR)/build/sim/fes-de25-core-pilot" \
		boards/de25nano/core_pilot/fes_de25_core_pilot_standard.v \
		boards/de25nano/core_pilot/fes_de25_core_pilot_video.v \
		cores/fes-ramtest/rtl/ram_font.v \
		cores/fes-common/rtl/fes_core_mailbox.v \
		cores/fes-common/rtl/fes_display_cdc.v \
		boards/de25nano/shared-rtl/fes_gp_crossing.v \
		boards/de25nano/shared-rtl/fes_menu_control.v \
		boards/de25nano/scanout/fes_de25_min_session_display.v \
		boards/de25nano/scanout/fes_de25_min_scanout.v \
		build/sim/fes-de25-core-pilot/fes_de25_computer_transport.v \
		"$(CURDIR)/boards/de25nano/core_pilot/sim/core_pilot_tb.cpp"
	@build/sim/fes-de25-core-pilot/Vfes_de25_core_pilot_standard

sim-fes-apple2-machine: apple2-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-apple2-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module apple2_sim_top $(APPLE2_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-apple2-machine" \
		-Icores/fes-apple2/expansions \
		cores/fes-apple2/sim/apple2_sim_top.sv $(APPLE2_RTL) \
		cores/fes-apple2/rtl/apple2_slot_sockets.v cores/fes-apple2/expansions/probe.v \
		"$(CURDIR)/cores/fes-apple2/sim/machine_tb.cpp"
	@build/sim/fes-apple2-machine/Vapple2_sim_top --require-refs

sim-fes-apple2-board: apple2-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-apple2-board
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module top $(APPLE2_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-apple2-board" \
		cores/fes-apple2/sim/board_models.v cores/fes-apple2/rtl/top.v $(APPLE2_RTL) \
		cores/fes-common/rtl/fes_computer_mailbox.v cores/fes-common/rtl/fes_audio_output.v \
		cores/fes-common/rtl/fes_audio_i2s.v cores/fes-apple2/rtl/apple2_disk_store.v \
		cores/fes-apple2/rtl/apple2_keyboard.v cores/fes-apple2/rtl/apple2_audio.v \
		cores/fes-apple2/rtl/apple2_slot_sockets.v \
		"$(CURDIR)/cores/fes-apple2/sim/board_tb.cpp"
	@build/sim/fes-apple2-board/Vtop $(APPLE2_DIAGNOSTIC)/disk.dsk build/sim/fes-apple2-board

FES_Z80_NMOS_RTL := cores/fes-common/rtl/z80/fes_z80_alu.sv \
	cores/fes-common/rtl/z80/fes_z80_engine.sv cores/fes-common/rtl/z80/fes_z80_bus.sv \
	cores/fes-common/rtl/z80/fes_z80_nmos.sv

# Native core families' targets (ADR 0013): in-tree or assembled by
# scripts/native_core.py from a family repository's fes/core.mk.
include $(sort $(wildcard cores/*/core.mk))

.PHONY: sim-fes-6502 sim-fes-6502-functional sim-fes-6502-vectors
sim-fes-6502-vectors:
	$(require_local_sim)
	@mkdir -p build/sim/fes-6502-vectors
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --public-flat-rw --top-module cpu6502 \
		--Mdir build/sim/fes-6502-vectors cores/fes-common/rtl/cpu6502/cpu6502.v \
		cores/fes-common/rtl/cpu6502/cpu6502_alu.v "$(CURDIR)/cores/fes-common/sim/cpu6502_vectors_tb.cpp"
	$(PYTHON) cores/fes-common/sim/cpu6502_vectors.py build/sim/fes-6502-vectors/Vcpu6502 \
		$(if $(VECTORS_6502_DIR),--directory "$(VECTORS_6502_DIR)")

sim-fes-6502: sim-fes-6502-vectors
	$(require_local_sim)
	@mkdir -p build/sim/fes-6502
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module cpu6502_alu \
		--Mdir build/sim/fes-6502 cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-common/sim/cpu6502_arithmetic_tb.cpp"
	@build/sim/fes-6502/Vcpu6502_alu

sim-fes-6502-functional:
	$(require_local_sim)
	@echo "fa12bfc761e6f9057e4cc01a665a7b800ff01ae91f598af1e39a1201d01953fd  $(FUNCTIONAL_6502_BIN)" | sha256sum -c -
	@mkdir -p build/sim/fes-6502-functional
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 \
		--Mdir build/sim/fes-6502-functional cores/fes-common/rtl/cpu6502/cpu6502.v \
		cores/fes-common/rtl/cpu6502/cpu6502_alu.v "$(CURDIR)/cores/fes-common/sim/cpu6502_functional_tb.cpp"
	@build/sim/fes-6502-functional/Vcpu6502 "$(FUNCTIONAL_6502_BIN)"

sg1000-diagnostic:
	@mkdir -p build/diagnostics/fes-sg1000
	$(PYTHON) cores/fes-sg1000/diagnostic/generate.py \
		--output build/diagnostics/fes-sg1000/graphics-i.rom \
		--preview build/diagnostics/fes-sg1000/graphics-i.ppm
	$(PYTHON) cores/fes-sg1000/diagnostic/generate.py --pad-to 16384 \
		--output build/diagnostics/fes-sg1000/graphics-i-16k.rom \
		--hex-output build/diagnostics/fes-sg1000/graphics-i-16k.hex
	$(PYTHON) cores/fes-sg1000/diagnostic/generate.py --controllers \
		--output build/diagnostics/fes-sg1000/controller.rom \
		--preview build/diagnostics/fes-sg1000/controller.ppm
	$(PYTHON) cores/fes-sg1000/diagnostic/generate.py --controllers --pad-to 16384 \
		--output build/diagnostics/fes-sg1000/controller-16k.rom
	$(PYTHON) cores/fes-sg1000/diagnostic/generate.py --sound --pad-to 16384 \
		--output build/diagnostics/fes-sg1000/sound-16k.rom

sim-fes-sg1000: sim-fes-z80-timing sg1000-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-sg1000-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sg1000_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sg1000-machine" \
		cores/fes-sg1000/rtl/sg1000_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		cores/fes-common/rtl/fes_sn76489.sv \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-sg1000/sim/machine_tb.cpp"
	@build/sim/fes-sg1000-machine/Vsg1000_machine \
		build/diagnostics/fes-sg1000/graphics-i.rom \
		build/diagnostics/fes-sg1000/controller.rom

sim-fes-sg1000-oss: sim-fes-z80-timing sg1000-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-sg1000-machine-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sg1000_machine -Wall \
		-DFES_SG1000_OSS=1 -DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_SG1000_OSS=1 -DFES_COLECO_OSS=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sg1000-machine-oss" \
		cores/fes-sg1000/rtl/sg1000_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		cores/fes-common/rtl/fes_sn76489.sv \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-sg1000/sim/machine_tb.cpp"
	@build/sim/fes-sg1000-machine-oss/Vsg1000_machine \
		build/diagnostics/fes-sg1000/graphics-i.rom \
		build/diagnostics/fes-sg1000/controller.rom

sim-fes-sg1000-rom-link: sim-fes-z80-timing sg1000-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-sg1000-rom-link
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sg1000_machine -Wall \
		-DFES_SG1000_OSS=1 -DFES_SG1000_ROM_LINK=1 -DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_SG1000_ROM_LINK=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		-Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sg1000-rom-link" \
		cores/fes-sg1000/rtl/sg1000_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-sg1000/rtl/sg1000_rom_link.v \
		cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		cores/fes-common/rtl/fes_sn76489.sv \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-sg1000/sim/machine_tb.cpp"
	@build/sim/fes-sg1000-rom-link/Vsg1000_machine \
		build/diagnostics/fes-sg1000/graphics-i-16k.rom

.PHONY: sim-fes-sg1000-gp-audio
sim-fes-sg1000-gp-audio: sim-fes-sg1000-gp-media
	$(require_local_sim)
	@mkdir -p build/sim/fes-sg1000-gp-audio
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sg1000_application_gp -Wall \
		-DFES_SG1000_ROM_LINK=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM -Wno-PINCONNECTEMPTY \
		-Icores/fes-common/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sg1000-gp-audio" \
		cores/fes-sg1000/rtl/sg1000_application_gp.v cores/fes-common/rtl/fes_application_gp.v \
		cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-sg1000/sim/gp_audio_tb.cpp"
	@build/sim/fes-sg1000-gp-audio/Vsg1000_application_gp

.PHONY: sim-fes-sg1000-gp-media
sim-fes-sg1000-gp-media:
	$(require_local_sim)
	@mkdir -p build/sim/fes-sg1000-gp-media
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sg1000_application_gp -Wall \
		-DFES_COLECO_OSS=1 \
		-Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM -Wno-PINCONNECTEMPTY \
		-Icores/fes-common/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sg1000-gp-media" \
		cores/fes-sg1000/rtl/sg1000_application_gp.v cores/fes-common/rtl/fes_application_gp.v \
		cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-sg1000/sim/gp_media_tb.cpp"
	@build/sim/fes-sg1000-gp-media/Vsg1000_application_gp

.PHONY: sim-fes-sg1000-quartus
sim-fes-sg1000-quartus:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_sg1000_quartus.py

build-fes-sg1000-quartus:
	$(PYTHON) scripts/build_fes_sg1000.py --root "$(CURDIR)"

build-fes-sg1000:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_sg1000_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: build-fes-apple2
build-fes-apple2:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_apple2_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: sms-diagnostic
sms-diagnostic:
	@mkdir -p build/diagnostics/fes-sms
	$(PYTHON) cores/fes-sms/diagnostic/generate.py \
		--output build/diagnostics/fes-sms/mode4.rom \
		--preview build/diagnostics/fes-sms/mode4.ppm
	$(PYTHON) cores/fes-sms/diagnostic/generate.py --pad-to 32768 \
		--output build/diagnostics/fes-sms/mode4-32k.rom \
		--hex-output build/diagnostics/fes-sms/mode4-32k.hex
	$(PYTHON) cores/fes-sms/diagnostic/generate.py --interactive \
		--output build/diagnostics/fes-sms/mode4-hil.rom \
		--preview build/diagnostics/fes-sms/mode4-hil.ppm
	$(PYTHON) cores/fes-sms/diagnostic/generate.py --interactive --pad-to 32768 \
		--output build/diagnostics/fes-sms/mode4-hil-32k.rom

sim-fes-sms: sim-fes-z80-timing sms-diagnostic sim-fes-audio-output
	$(require_local_sim)
	@mkdir -p build/sim/fes-sms-gp
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_gp -Wall $(VERILATOR_UNOPTPUBLIC) --public \
		-Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM -Wno-UNUSEDSIGNAL \
		-Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-BLKSEQ \
		-GENABLE_MEDIA_STREAM=1 -GENABLE_AUDIO=1 \
		-Icores/fes-sms/generated -Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sms-gp" \
		cores/fes-common/rtl/fes_computer_gp.v cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-sms/sim/stream_tb.cpp"
	@build/sim/fes-sms-gp/Vfes_computer_gp \
		"$(CURDIR)/cores/fes-sms/generated/stream-exchanges.json"
	@mkdir -p build/sim/fes-sms-vdp
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sms_vdp -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		--Mdir "$(CURDIR)/build/sim/fes-sms-vdp" \
		cores/fes-sms/rtl/sms_vdp.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		"$(CURDIR)/cores/fes-sms/sim/vdp_tb.cpp"
	@build/sim/fes-sms-vdp/Vsms_vdp
	@mkdir -p build/sim/fes-sms-psg
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sms_psg -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-BLKSEQ \
		--Mdir "$(CURDIR)/build/sim/fes-sms-psg" \
		cores/fes-sms/rtl/sms_psg.sv \
		"$(CURDIR)/cores/fes-sms/sim/psg_tb.cpp"
	@build/sim/fes-sms-psg/Vsms_psg
	@mkdir -p build/sim/fes-sms-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sms_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		-Icores/fes-sms/generated -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-sms-machine" \
		cores/fes-sms/rtl/sms_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-sms/rtl/sms_vdp.sv \
		cores/fes-sms/rtl/sms_psg.sv \
		cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-sms/sim/machine_tb.cpp"
	@build/sim/fes-sms-machine/Vsms_machine \
		build/diagnostics/fes-sms/mode4.rom

sim-fes-sms-rom-link-mailbox:
	$(require_local_sim)
	@mkdir -p build/sim/fes-sms-gp-rom-link
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_gp -Wall \
		-DFES_COLECO_OSS=1 -CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM -Wno-UNUSEDSIGNAL \
		-Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-BLKSEQ \
		-GENABLE_MEDIA_BLOB=0 -GENABLE_AUDIO=1 \
		-Icores/fes-sms/generated -Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sms-gp-rom-link" \
		cores/fes-common/rtl/fes_computer_gp.v cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-sms/sim/no_media_tb.cpp"
	@build/sim/fes-sms-gp-rom-link/Vfes_computer_gp

sim-fes-sms-oss: sim-fes-z80-timing sms-diagnostic sim-fes-sms-rom-link-mailbox sim-fes-audio-output
	$(require_local_sim)
	@mkdir -p build/sim/fes-sms-gp-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_computer_gp -Wall $(VERILATOR_UNOPTPUBLIC) --public \
		-DFES_COLECO_OSS=1 -CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM -Wno-UNUSEDSIGNAL \
		-Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-BLKSEQ \
		-GENABLE_MEDIA_STREAM=1 -GENABLE_AUDIO=1 \
		-Icores/fes-sms/generated -Icores/fes-coleco/generated \
		--Mdir "$(CURDIR)/build/sim/fes-sms-gp-oss" \
		cores/fes-common/rtl/fes_computer_gp.v cores/fes-common/rtl/coleco_dpram.v \
		"$(CURDIR)/cores/fes-sms/sim/stream_tb.cpp"
	@build/sim/fes-sms-gp-oss/Vfes_computer_gp \
		"$(CURDIR)/cores/fes-sms/generated/stream-exchanges.json"
	@mkdir -p build/sim/fes-sms-vdp-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sms_vdp -Wall \
		-DFES_COLECO_OSS=1 -CFLAGS "-DFES_COLECO_OSS=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		--Mdir "$(CURDIR)/build/sim/fes-sms-vdp-oss" \
		cores/fes-sms/rtl/sms_vdp.sv cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		"$(CURDIR)/cores/fes-sms/sim/vdp_tb.cpp"
	@build/sim/fes-sms-vdp-oss/Vsms_vdp
	@mkdir -p build/sim/fes-sms-machine-oss
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module sms_machine -Wall \
		-DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1 \
		-CFLAGS "-DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1" \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ \
		-Icores/fes-sms/generated -Icores/fes-coleco/generated -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-sms-machine-oss" \
		cores/fes-sms/rtl/sms_machine.sv cores/fes-common/rtl/fes_z80_ce.sv cores/fes-sms/rtl/sms_rom_link.v cores/fes-sms/rtl/sms_vdp.sv \
		cores/fes-sms/rtl/sms_psg.sv \
		cores/fes-common/rtl/coleco_vdp.sv \
		cores/fes-common/rtl/coleco_dpram.v cores/fes-common/rtl/coleco_video_dpram.v \
		$(FES_Z80_NMOS_RTL) \
		"$(CURDIR)/cores/fes-sms/sim/machine_tb.cpp"
	@build/sim/fes-sms-machine-oss/Vsms_machine \
		build/diagnostics/fes-sms/mode4-32k.rom

.PHONY: sim-fes-sms-quartus
sim-fes-sms-quartus:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_sms_quartus.py

build-fes-sms-quartus:
	$(PYTHON) scripts/build_fes_sms.py --root "$(CURDIR)"

build-fes-sms:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_sms_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-pong:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_pong.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

toolchain:
	@$(SHARED_MAKE_ENV)scripts/bootstrap.sh

toolchain-fes:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-menu:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-menu/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-menu") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-pong:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-pong/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-pong") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: toolchain-fes-atari-st
toolchain-fes-atari-st:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-atari-st/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-atari-st") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: toolchain-fes-ramtest
toolchain-fes-ramtest:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-ramtest/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-ramtest") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-zx81: toolchain-zx81-expansion

.PHONY: toolchain-zx81-expansion
toolchain-zx81-expansion:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-zx81/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/zx81-expansion") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-coleco: toolchain-fes-coleco-sgm

.PHONY: toolchain-fes-coleco-sgm
toolchain-fes-coleco-sgm:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-coleco/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-coleco-socket-v2") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-sg1000:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-sg1000/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-sg1000") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-apple2:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-apple2/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-apple2") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-sms:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-sms/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-sms") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-riscv:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-riscv/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-riscv") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

toolchain-fes-pc386:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-pc386/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-pc386") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

# The i386 sims (scripts/i386_verilator.py) take Verilator from the install
# this lock pins.
toolchain-fes-i386:
	@test -n "$(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE))" || { echo 'toolchain-fes-i386 needs CACHE_ROOT (the shared toolchain cache)' >&2; exit 2; }
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-common/rtl/i386/toolchain.lock" \
	FES_TOOLCHAIN_GPU_ROUTER=OFF scripts/bootstrap.sh

toolchain-check:
	@$(SHARED_MAKE_ENV)scripts/bootstrap.sh --check-prereqs

# Report the shared tool installs no toolchain.lock on origin/main pins and
# nobody used in KEEP_DAYS (default 14). APPLY=1 removes them; MAX_GB (or
# FES_TOOLCHAIN_CACHE_MAX_GB) caps retained cache size in GiB by evicting
# oldest unpinned installs first; LEGACY_SLOTS=1 also considers the per-lock
# slots/ of the old cache layout. GPU_ROUTERS (e.g. "HIP OFF") or GPU_ROUTER
# selects which nextpnr GPU lanes count as pinned (defaults to every lane this
# host can build); HIP_ARCHITECTURES and CUDA_ARCHITECTURES override the
# corresponding device architecture lists. Installs whose lock a running build
# or consumer holds are never removed.
toolchain-prune:
	@test -n "$(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE))" || { echo 'toolchain-prune needs CACHE_ROOT (the shared toolchain cache)' >&2; exit 2; }
	@"$(PYTHON)" scripts/toolchain_cache_maintenance.py prune --root "$(CURDIR)" --cache "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)" \
	$(if $(strip $(KEEP_DAYS)),--keep-days "$(KEEP_DAYS)",) \
	$(if $(strip $(MAX_GB)),--max-gb "$(MAX_GB)",) \
	$(foreach router,$(strip $(GPU_ROUTERS) $(GPU_ROUTER)),--gpu-router "$(router)") \
	$(if $(strip $(HIP_ARCHITECTURES)),--hip-architectures "$(HIP_ARCHITECTURES)",) \
	$(if $(strip $(CUDA_ARCHITECTURES)),--cuda-architectures "$(CUDA_ARCHITECTURES)",) \
	$(if $(filter 1,$(APPLY)),--apply,) $(if $(filter 1,$(LEGACY_SLOTS)),--legacy-slots,)

doctor:
	@if [ -n "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)" ]; then \
		$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) "$(PYTHON)" scripts/doctor.py; \
	else \
		bash -c '. scripts/env.sh; exec "$$1" scripts/doctor.py' _ "$(PYTHON)"; \
	fi

doctor-strict:
	@if [ -n "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)" ]; then \
		$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) "$(PYTHON)" scripts/doctor.py --strict oss; \
	else \
		bash -c '. scripts/env.sh; exec "$$1" scripts/doctor.py --strict oss' _ "$(PYTHON)"; \
	fi

sim:
	$(require_exp)
	$(require_local_sim)
	@bash -c 'set -euo pipefail; source scripts/env.sh; exec scripts/run_sim.sh --experiment "$$EXP"'

oss:
	$(require_exp)
	@scripts/build_oss.sh --experiment "$$EXP"

export-core-package:
	@test -n "$(PACKAGE_MANIFEST)" || { printf '%s\n' 'PACKAGE_MANIFEST is required' >&2; exit 2; }
	@test -n "$(PACKAGE_RBF)" || { printf '%s\n' 'PACKAGE_RBF is required' >&2; exit 2; }
	@$(PYTHON) scripts/export_core_package.py --manifest "$(PACKAGE_MANIFEST)" --rbf "$(PACKAGE_RBF)" --output "$(PACKAGE_OUTPUT)"

program:
	@scripts/program.py

clean:
	$(require_exp)
	@printf 'target not implemented in this task\n' >&2
	@exit 2

.PHONY: kit-session
kit-session:
	$(PYTHON) scripts/kit.py session --owner "$${KIT_OWNER:?set KIT_OWNER}" --purpose "$${KIT_PURPOSE:?set KIT_PURPOSE}"

.PHONY: sim-fes-coleco-stream sim-fes-coleco-stream-oss
sim-fes-coleco-stream sim-fes-coleco-stream-oss:
	$(require_local_sim)
	@mkdir -p build/sim/$@
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module coleco_application_gp -Wall \
		$(if $(findstring -oss,$@),-DFES_COLECO_OSS=1,) \
		-Wno-PINCONNECTEMPTY -Wno-UNUSEDSIGNAL --public-flat-rw \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/$@" \
		cores/fes-common/rtl/fes_application_gp.v cores/fes-coleco/rtl/coleco_application_gp.v \
		cores/fes-common/rtl/coleco_dpram.v "$(CURDIR)/cores/fes-coleco/sim/stream_tb.cpp"
	@build/sim/$@/Vcoleco_application_gp cores/fes-common/generated/stream-exchanges.json

.PHONY: coleco-stream-diagnostic
coleco-stream-diagnostic:
	python3 cores/fes-coleco/diagnostic/generate.py --stream-size 24576 --output build/diagnostics/fes-coleco/stream-24k.rom
	python3 cores/fes-coleco/diagnostic/generate.py --stream-size 32767 --output build/diagnostics/fes-coleco/stream-odd.rom
	python3 cores/fes-coleco/diagnostic/generate.py --stream-size 32768 --output build/diagnostics/fes-coleco/stream-32k.rom --preview build/diagnostics/fes-coleco/stream-pass.ppm

.PHONY: sim-fes-menu
sim-fes-menu:
	$(PYTHON) scripts/sim_fes_menu.py --verilator $(VERILATOR)

.PHONY: build-fes-menu-pattern
build-fes-menu-pattern:
	$(FES_SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_menu.py $(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE),--cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

.PHONY: build-fes-menu-ddr
build-fes-menu-ddr:
	$(FES_SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_menu.py --mode ddr $(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE),--cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

.PHONY: build-fes-menu-package
build-fes-menu-package:
	$(FES_SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_menu_package.py $(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE),--cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

.PHONY: sim-fes-zx81-clock sim-fes-zx81-ay
sim-fes-zx81-clock:
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-clock
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine_clock -Wall -Wno-UNUSEDSIGNAL \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-clock" \
		cores/fes-zx81/rtl/zx81_machine_clock.v "$(CURDIR)/cores/fes-zx81/sim/clock_tb.cpp"
	@build/sim/fes-zx81-clock/Vzx81_machine_clock
sim-fes-zx81-ay:
	@python3 -m unittest tests.test_zonx_ay tests.test_zonx_firmware -v

.PHONY: sim-fes-z80-timing
sim-fes-z80-timing:
	$(require_local_sim)
	@mkdir -p build/sim/fes-z80-timing
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module fes_z80_ce -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-z80-timing" \
		cores/fes-common/rtl/fes_z80_ce.sv "$(CURDIR)/cores/fes-coleco/sim/cpu_ce_tb.cpp"
	@build/sim/fes-z80-timing/Vfes_z80_ce

.PHONY: sim-fes-z80-pin-trace
sim-fes-z80-pin-trace:
	$(require_local_sim)
	$(PYTHON) scripts/test_fes_z80_pin_trace.py --self-test --verilator "$(VERILATOR)"

.PHONY: sim-fes-z80
sim-fes-z80: sim-fes-z80-pin-trace
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_z80.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-sh4
sim-fes-sh4: sim-fes-aica-sdram
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/rtl/sh4 test VERILATOR="$(VERILATOR)"
	$(MAKE) -C cores/fes-common/rtl/holly test VERILATOR="$(VERILATOR)"

.PHONY: sim-fes-aica-sdram
sim-fes-aica-sdram:
	$(require_local_sim)
	$(MAKE) -C boards/de25nano/dreamcast test-aica-sdram VERILATOR="$(VERILATOR)" \
		BUILD_DIR="$(CURDIR)/build/sim/fes-aica-sdram"

# Original RV32I CPU lane and the fes.riscv package built on it.
.PHONY: sim-fes-riscv build-fes-riscv
sim-fes-riscv:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_riscv.py --verilator "$(VERILATOR)"

build-fes-riscv:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_riscv.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)$(if $(strip $(GPU_ROUTER)), --gpu-router "$(GPU_ROUTER)",)

# Atari 520ST motherboard, shared memory and optional stock-firmware boot.
ST_CORE := cores/fes-atari-st
ST_CPU := cores/fes-common/rtl/m68000
ST_MFP_WAIT_STATES ?= 4
ST_DIAGNOSTIC := $(CURDIR)/build/diagnostics/fes-atari-st
ST_CPU_RTL := $(ST_CPU)/m68000_pkg.sv $(ST_CPU)/m68000_ucode.sv $(ST_CPU)/m68000_decode.sv $(ST_CPU)/m68000_alu.sv \
	$(ST_CPU)/m68000_muldiv.sv $(ST_CPU)/m68000_bus.sv $(ST_CPU)/m68000.sv
ST_VIDEO_RTL := $(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CORE)/rtl/st_video.sv cores/fes-common/rtl/fes_video_part_direct.v \
	cores/fes-common/rtl/fes_video_part_scanlines.v
ST_MACHINE_RTL := $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
	$(ST_CORE)/expansions/st_probe.sv $(ST_VIDEO_RTL) $(ST_CPU_RTL)
ST_IO_RTL := $(ST_CORE)/rtl/st_io.sv $(ST_CORE)/rtl/st_mfp.sv \
	$(ST_CORE)/rtl/st_acia.sv $(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_ym2149.sv $(ST_CORE)/rtl/st_ym_filter.sv $(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv \
	$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv cores/fes-common/rtl/ay/zonx_ay.v

.PHONY: atari-st-diagnostic sim-fes-atari-st sim-fes-atari-st-machine sim-fes-atari-st-video
atari-st-diagnostic:
	$(PYTHON) $(ST_CORE)/diagnostic/firmware.py --out $(ST_DIAGNOSTIC)

sim-fes-atari-st: sim-fes-atari-st-ym-counter sim-fes-atari-st-ym-filter sim-fes-atari-st-ym-mixer sim-fes-atari-st-machine sim-fes-atari-st-video sim-fes-atari-st-mfp sim-fes-atari-st-mfp-bus sim-fes-atari-st-mfp-iack-timing sim-fes-atari-st-ram-bus sim-fes-atari-st-input-audio sim-fes-atari-st-io sim-fes-atari-st-psg-wait sim-fes-atari-st-floppy sim-fes-atari-st-floppy-write sim-fes-atari-st-media-port sim-fes-atari-st-media-lifecycle sim-fes-computer-interaction sim-fes-atari-st-mailbox-direct sim-fes-atari-st-memory sim-fes-atari-st-video-adapter sim-fes-atari-st-native-video sim-fes-atari-st-cache-write-coherence sim-fes-atari-st-native-border sim-fes-atari-st-shifter-output sim-fes-atari-st-short-line-video sim-fes-atari-st-media sim-fes-atari-st-media-geometry

sim-fes-atari-st-machine: atari-st-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_sim_top \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-machine" \
		$(ST_CORE)/sim/st_sim_top.sv $(ST_MACHINE_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/machine_tb.cpp" -CFLAGS '-O2'
	@cd build/sim/fes-atari-st-machine && ./Vst_sim_top "$(ST_DIAGNOSTIC)"

sim-fes-atari-st-video:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_video_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-video" \
		$(ST_CORE)/sim/st_video_sim_top.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/video_tb.cpp" -CFLAGS '-O2'
	@build/sim/fes-atari-st-video/Vst_video_sim_top

.PHONY: sim-fes-atari-st-mfp sim-fes-atari-st-input-audio sim-fes-atari-st-floppy sim-fes-atari-st-emutos
sim-fes-atari-st-mfp:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_mfp -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp" \
		$(ST_CORE)/rtl/st_mfp.sv "$(CURDIR)/$(ST_CORE)/sim/mfp_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-mfp/Vst_mfp

sim-fes-atari-st-input-audio:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-input-audio
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_input_audio_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-input-audio" \
		$(ST_CORE)/sim/st_input_audio_sim_top.sv $(ST_CORE)/rtl/st_acia.sv \
		$(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_ym2149.sv $(ST_CORE)/rtl/st_ym_filter.sv $(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv cores/fes-common/rtl/ay/zonx_ay.v \
		"$(CURDIR)/$(ST_CORE)/sim/input_audio_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-input-audio/Vst_input_audio_sim_top

sim-fes-atari-st-floppy:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-floppy
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_floppy -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-floppy" \
		$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv "$(CURDIR)/$(ST_CORE)/sim/floppy_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-floppy/Vst_floppy

.PHONY: sim-fes-atari-st-floppy-write sim-fes-computer-interaction sim-fes-atari-st-mailbox-direct sim-fes-atari-st-media-port sim-fes-atari-st-media-lifecycle
sim-fes-atari-st-floppy-write:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-floppy-write
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_floppy -Wall "-GENABLE_WRITE=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-floppy-write" \
		$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv \
		"$(CURDIR)/$(ST_CORE)/sim/floppy_write_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-floppy-write/Vst_floppy

sim-fes-computer-interaction:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module computer_interaction_sim_top -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/computer-interaction" \
		cores/fes-common/sim/computer_interaction_sim_top.sv cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		$(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_acia.sv \
		"$(CURDIR)/cores/fes-common/sim/computer_interaction_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/computer-interaction/Vcomputer_interaction_sim_top

sim-fes-atari-st-mailbox-direct:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-mailbox-direct
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module mailbox_direct_compare_top -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-mailbox-direct" \
		cores/fes-common/sim/mailbox_direct_compare_top.sv \
		cores/fes-common/rtl/fes_computer_mailbox.v cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		"$(CURDIR)/cores/fes-common/sim/mailbox_direct_compare_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mailbox-direct/Vmailbox_direct_compare_top \
		"$(CURDIR)/cores/fes-common/generated/computer-exchanges.json"

sim-fes-atari-st-media-port:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module st_media_port -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-media-port" \
		$(ST_CORE)/rtl/st_media_port.sv "$(CURDIR)/$(ST_CORE)/sim/media_port_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-port/Vst_media_port

sim-fes-atari-st-media-lifecycle:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module st_media_lifecycle_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media-lifecycle" \
		$(ST_CORE)/sim/st_media_lifecycle_sim_top.sv cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		$(ST_CORE)/rtl/st_floppy_writer.sv $(ST_CORE)/rtl/st_media_writer.sv $(ST_CORE)/rtl/st_media_port.sv \
		"$(CURDIR)/$(ST_CORE)/sim/media_lifecycle_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-lifecycle/Vst_media_lifecycle_sim_top

sim-fes-atari-st-emutos:
	$(require_local_sim)
	@test -n "$(EMUTOS_ROM)" || (echo 'Set EMUTOS_ROM to a 192 KiB ST image'; exit 1)
	@mkdir -p build/sim/fes-atari-st-emutos
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_sim_top \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-emutos" \
		$(ST_CORE)/sim/st_boot_sim_top.sv $(ST_CORE)/rtl/st_system.sv \
		$(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv $(ST_IO_RTL) \
		$(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_tb.cpp" -CFLAGS '-O3 -std=c++17'
	@cd build/sim/fes-atari-st-emutos && ./Vst_boot_sim_top "$(abspath $(EMUTOS_ROM))"

.PHONY: sim-fes-atari-st-memory sim-fes-atari-st-video-adapter sim-fes-atari-st-native-video sim-fes-atari-st-native-border sim-fes-atari-st-media sim-fes-atari-st-media-geometry
.PHONY: sim-fes-atari-st-memory-slots
sim-fes-atari-st-memory-slots:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		"-GPHASE_SLOTS=1'b1" "-GPOSTED_CPU_WRITES=1'b1" "-GSINGLE_RANK_REFRESH=1'b1" "-GSLOT_REFRESH=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-slots" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_SLOT_POLICY=1'
	@build/sim/fes-atari-st-memory-slots/Vst_memory_sim_top

sim-fes-atari-st-memory: sim-fes-atari-st-memory-slots
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-memory build/sim/fes-atari-st-memory-legacy-refresh
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-memory/Vst_memory_sim_top
	@mkdir -p build/sim/fes-atari-st-memory-late-completion
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall -GEARLY_COMPLETION=0 \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-late-completion" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" -CFLAGS '-O2 -std=c++17 -DST_EARLY_COMPLETION=0'
	@build/sim/fes-atari-st-memory-late-completion/Vst_memory_sim_top
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		-GEARLY_COMPLETION=0 "-GREFRESH_WAIT_CYCLES=14'd16" --Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-legacy-refresh" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_REFRESH_WAIT_CYCLES=16 -DST_EARLY_COMPLETION=0'
	@build/sim/fes-atari-st-memory-legacy-refresh/Vst_memory_sim_top
	@mkdir -p build/sim/fes-atari-st-memory-registered-input
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall "-GREGISTERED_READ_INPUT=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-registered-input" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_REGISTERED_READ_INPUT=1'
	@build/sim/fes-atari-st-memory-registered-input/Vst_memory_sim_top

sim-fes-atari-st-video-adapter:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_video_adapter_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-video-adapter" \
		$(ST_CORE)/sim/st_video_adapter_sim_top.sv $(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/video_adapter_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-video-adapter/Vst_video_adapter_sim_top

.PHONY: sim-fes-atari-st-native-border
sim-fes-atari-st-native-border:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-native-border"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_native_border -Wall -GEVENT_BITS=5 \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-native-border" \
		$(ST_CORE)/rtl/st_native_border.sv "$(CURDIR)/$(ST_CORE)/sim/native_border_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-native-border/Vst_native_border

.PHONY: sim-fes-atari-st-short-line-video
sim-fes-atari-st-short-line-video:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-short-line-video"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_shifter_output_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-short-line-video" \
		$(ST_CORE)/sim/st_shifter_output_sim_top.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CORE)/rtl/st_native_border.sv \
		"$(CURDIR)/$(ST_CORE)/sim/short_line_video_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-short-line-video/Vst_shifter_output_sim_top

.PHONY: sim-fes-atari-st-cache-write-coherence
sim-fes-atari-st-cache-write-coherence: sim-fes-atari-st-native-video
	@build/sim/fes-atari-st-native-video/Vst_native_video_sim_top --cache-write-coherence
	@for plane in 0 1 2 3; do \
		for phase in 221 223 225 227 229 231 233 235; do \
			build/sim/fes-atari-st-native-video/Vst_native_video_sim_top --cache-word-boundary $$plane $$phase || exit $$?; \
		done; \
	done

sim-fes-atari-st-native-video:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-native-video"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_native_video_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-native-video" \
		$(ST_CORE)/sim/st_native_video_sim_top.sv $(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/native_video_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-native-video/Vst_native_video_sim_top

sim-fes-atari-st-media:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_media_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media" \
		$(ST_CORE)/sim/st_media_sim_top.sv $(ST_CORE)/rtl/st_media_writer.sv \
		cores/fes-common/rtl/fes_computer_mailbox_direct.v "$(CURDIR)/$(ST_CORE)/sim/media_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media/Vst_media_sim_top

sim-fes-atari-st-media-geometry:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-media-geometry
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_media_sim_top -Wall "-GGEOMETRY=1'b1" \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media-geometry" \
		$(ST_CORE)/sim/st_media_sim_top.sv $(ST_CORE)/rtl/st_media_writer.sv \
		cores/fes-common/rtl/fes_computer_mailbox_direct.v "$(CURDIR)/$(ST_CORE)/sim/media_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-geometry/Vst_media_sim_top geometry

.PHONY: fetch-fes-atari-st-emutos sim-fes-atari-st-io sim-fes-atari-st-emutos-memory build-fes-atari-st
fetch-fes-atari-st-emutos:
	$(PYTHON) scripts/fetch_atari_st_emutos.py

sim-fes-atari-st-io:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) --Mdir "$(CURDIR)/build/sim/fes-atari-st-io" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/io_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-io/Vst_io_sim_top

.PHONY: sim-fes-atari-st-mfp-bus
sim-fes-atari-st-mfp-bus:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-mfp-bus
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_sim_top \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-bus" \
		$(ST_CORE)/sim/st_boot_sim_top.sv $(ST_CORE)/rtl/st_system.sv \
		$(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv $(ST_IO_RTL) \
		$(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_bus_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@cd build/sim/fes-atari-st-mfp-bus && ./Vst_boot_sim_top
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GMFP_WAIT_STATES=4 --Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-wait" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_wait_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mfp-wait/Vst_io_sim_top

EMUTOS_SECONDS ?= 8
EMUTOS_CAPTURE ?= $(CURDIR)/build/sim/fes-atari-st-boot-memory/emutos-sdram
sim-fes-atari-st-emutos-memory:
	$(require_local_sim)
	@test -n "$(EMUTOS_ROM)" || (echo 'Set EMUTOS_ROM to a 192 KiB ST image'; exit 1)
	@mkdir -p build/sim/fes-atari-st-boot-memory
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_memory_sim_top -Wno-WIDTH \
		-GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) -Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-boot-memory" \
		$(ST_CORE)/sim/st_boot_memory_sim_top.sv $(ST_CORE)/sim/st_memory_sim_top.sv \
		$(ST_CORE)/rtl/st_system.sv $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
		$(ST_CORE)/rtl/st_memory.sv cores/fes-ramtest/rtl/sdram_addon_port.v \
		$(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) $(ST_IO_RTL) $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_memory_tb.cpp" -CFLAGS '-O3 -std=c++17'
	@cd build/sim/fes-atari-st-boot-memory && ./Vst_boot_memory_sim_top \
		"$(abspath $(EMUTOS_ROM))" "$(EMUTOS_SECONDS)" "$(abspath $(EMUTOS_CAPTURE))"

.PHONY: sim-fes-atari-st-ram-bus sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1
sim-fes-atari-st-ram-bus: sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1

sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1: sim-fes-atari-st-ram-bus-%:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-ram-bus-$*
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_memory_sim_top -Wno-WIDTH \
		-GEARLY_COMPLETION=$* -GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) -Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-ram-bus-$*" \
		$(ST_CORE)/sim/st_boot_memory_sim_top.sv $(ST_CORE)/sim/st_memory_sim_top.sv \
		$(ST_CORE)/rtl/st_system.sv $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
		$(ST_CORE)/rtl/st_memory.sv cores/fes-ramtest/rtl/sdram_addon_port.v \
		$(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) $(ST_IO_RTL) $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_memory_tb.cpp" -CFLAGS '-O3 -std=c++17 -DST_RAM_BUS_PROBE -DST_EARLY_COMPLETION=$*'
	@cd build/sim/fes-atari-st-ram-bus-$* && ./Vst_boot_memory_sim_top

ST_VIDEO_OUTPUT ?= direct
build-fes-atari-st:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_atari_st_oss.py --root "$(CURDIR)" \
		--video-output "$(ST_VIDEO_OUTPUT)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: build-fes-atari-st-card
ST_SHELL ?= build/fes-atari-st-oss
build-fes-atari-st-card:
	@test -n "$(ST_PACKAGE)" || (echo 'Set ST_PACKAGE to the exact sealed shell package'; exit 1)
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_atari_st_slot_card.py --root "$(CURDIR)" \
		--shell "$(ST_SHELL)" --package "$(ST_PACKAGE)" --slot 1 --card probe \
		$(if $(strip $(CACHE_ROOT)),--cache-root "$(CACHE_ROOT)",) $(if $(GPU_DEVICE),--gpu "$(GPU_DEVICE)",)

.PHONY: build-fes-atari-st-video-part sim-fes-atari-st-video-parts
ST_VIDEO_PART ?= direct
ST_VIDEO_PART_SEED ?= 4
build-fes-atari-st-video-part:
	@test -n "$(ST_PACKAGE)" || (echo 'Set ST_PACKAGE to the exact sealed ST shell package'; exit 1)
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_atari_st_video_part.py --shell "$(ST_SHELL)" --package "$(ST_PACKAGE)" \
		--variant "$(ST_VIDEO_PART)" --seed "$(ST_VIDEO_PART_SEED)" \
		$(if $(strip $(CACHE_ROOT)),--cache-root "$(CACHE_ROOT)",) $(if $(GPU_DEVICE),--gpu "$(GPU_DEVICE)",)

sim-fes-atari-st-video-parts:
	$(require_local_sim)
	$(PYTHON) scripts/sim_atari_st_video_parts.py

.PHONY: sim-fes-atari-st-ym-counter
sim-fes-atari-st-ym-counter:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-ym-counter
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_counter_sim_top -Wall -Wno-UNUSEDSIGNAL \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-counter" \
		$(ST_CORE)/sim/st_ym_counter_sim_top.sv cores/fes-common/rtl/ay/zonx_ay.v \
		"$(CURDIR)/$(ST_CORE)/sim/ym_counter_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-ym-counter/Vst_ym_counter_sim_top

.PHONY: sim-fes-atari-st-ym-mixer
sim-fes-atari-st-ym-mixer:
	$(require_local_sim)
	$(PYTHON) scripts/generate_st_ym_mix_rom.py --check
	@mkdir -p build/sim/fes-atari-st-ym-mixer
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_mixer -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-mixer" \
		$(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv \
		"$(CURDIR)/$(ST_CORE)/sim/ym_mixer_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-ym-mixer/Vst_ym_mixer

.PHONY: sim-fes-atari-st-ym-filter
sim-fes-atari-st-ym-filter:
	$(require_local_sim)
	@set -e; for profile in scaled nominal; do \
		if [ "$$profile" = scaled ]; then chip=500000; fabric=8000000; else chip=2005311; fabric=52224000; fi; \
		mkdir -p build/sim/fes-atari-st-ym-filter-$$profile; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_filter -Wall \
			-GCHIP_CLOCK_HZ=$$chip --Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-filter-$$profile" \
			$(ST_CORE)/rtl/st_ym_filter.sv "$(CURDIR)/$(ST_CORE)/sim/ym_filter_tb.cpp" \
			-CFLAGS "-O2 -std=c++17 -DST_YM_FILTER_TEST_CHIP_HZ=$$chip -DST_YM_FILTER_TEST_SYS_HZ=$$fabric"; \
		build/sim/fes-atari-st-ym-filter-$$profile/Vst_ym_filter; \
	done

.PHONY: sim-fes-atari-st-shifter-output
sim-fes-atari-st-shifter-output:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-shifter-output"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_shifter_output_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-shifter-output" \
		$(ST_CORE)/sim/st_shifter_output_sim_top.sv $(ST_CORE)/rtl/st_native_low_video.sv \
		$(ST_CORE)/rtl/st_native_border.sv "$(CURDIR)/$(ST_CORE)/sim/shifter_output_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-shifter-output/Vst_shifter_output_sim_top

.PHONY: sim-fes-atari-st-psg-wait
sim-fes-atari-st-psg-wait:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GPSG_WAIT_STATES=4 --Mdir "$(CURDIR)/build/sim/fes-atari-st-psg-wait" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/psg_wait_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-psg-wait/Vst_io_sim_top

.PHONY: sim-fes-atari-st-mfp-iack-timing
sim-fes-atari-st-mfp-iack-timing:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_mfp_iack_timing \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-iack-timing" \
		$(ST_CORE)/rtl/st_system.sv \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_iack_timing_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mfp-iack-timing/Vst_mfp_iack_timing

.PHONY: sim-fes-pcxt sim-fes-pcxt-machine
sim-fes-pcxt:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt.py --verilator "$(VERILATOR)"

sim-fes-pcxt-machine:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt.py --suite machine --verilator "$(VERILATOR)"

.PHONY: sim-fes-pcxt-fdc sim-fes-pcxt-write sim-fes-pcxt-media sim-fes-pcxt-mailbox sim-fes-pcxt-dos sim-fes-pcxt-dos-write sim-fes-pcxt-com sim-fes-pcxt-game sim-fes-pcxt-video
sim-fes-pcxt-fdc:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_fdc.py --verilator "$(VERILATOR)"

sim-fes-pcxt-write:
	$(require_local_sim)
	VERILATOR="$(VERILATOR)" $(PYTHON) scripts/sim_fes_pcxt_write.py

sim-fes-pcxt-media:
	$(require_local_sim)
	VERILATOR="$(VERILATOR)" $(PYTHON) scripts/sim_fes_pcxt_media.py
	VERILATOR="$(VERILATOR)" $(PYTHON) scripts/sim_fes_pcxt_media_diag.py

sim-fes-pcxt-mailbox:
	$(require_local_sim)
	VERILATOR="$(VERILATOR)" $(PYTHON) scripts/sim_fes_pcxt_mailbox.py

sim-fes-pcxt-dos:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --download --verilator "$(VERILATOR)"

# Original XT ROM build and isolated BIOS-service tests.
.PHONY: pcxt-fes-bios sim-fes-pcxt-fes-bios sim-fes-pcxt-fes-bios-services
pcxt-fes-bios:
	$(PYTHON) scripts/build_fes_xt_bios.py

sim-fes-pcxt-fes-bios:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --fes-bios --disk cores/fes-pcxt/firmware/freedos-1.4-xt-360.img --verilator "$(VERILATOR)"

sim-fes-pcxt-fes-bios-services:
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --fes-bios --scenario bios-services --verilator "$(VERILATOR)"

sim-fes-pcxt-dos-write:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --download --writable-test --verilator "$(VERILATOR)"

sim-fes-pcxt-com:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --scenario com --download --verilator "$(VERILATOR)"

sim-fes-pcxt-game:
	$(require_local_sim)
	@test -n "$(PCXT_DIGGER_EXE)" || { echo "Set PCXT_DIGGER_EXE to the separately acquired pinned executable" >&2; exit 1; }
	$(PYTHON) scripts/sim_fes_pcxt_dos.py --scenario game --download --digger-exe "$(PCXT_DIGGER_EXE)" --verilator "$(VERILATOR)"

sim-fes-pcxt-video:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt_video_dos.py --verilator "$(VERILATOR)"

PC286 := cores/fes-pc286
PC286_SPK := $(PC286)/vendor/spk286
PC286_PIT := cores/fes-common/vendor/kf8253
PC286_PIC := cores/fes-common/vendor/kf8259
PC286_AT := cores/fes-pc386
PC286_BUILD := build/sim/fes-pc286
PC286_PKG := $(PC286_SPK)/rtl/spk286_protected_pkg.sv $(PC286_SPK)/rtl/spk286_tss_pkg.sv

PC286_NATIVE_BUILD := build/sim/fes-pc286-native
PC286_NATIVE_RTL := $(wildcard $(PC286)/rtl/native/*.sv)
PC286_FLOPPY := cores/fes-pcxt/firmware/freedos-1.4-xt-360.img
PC286_REFERENCE := $(PC286)/sim/reference/harris-12mhz.tsv
PC286_GAME_BUILD := build/sim/fes-pc286-game
PC286_GAME_CLOCKS ?= 80_000_000
export PC286_GAME_PROGRAM PC286_GAME_INBOX PC286_GAME_SAVE PC286_GAME_RAM_WAITS
PC286_VGA_ROM := $(PC286_GAME_BUILD)/pc286-vgabios.bin
PC286_VGA_RTL := $(addprefix $(PC286_AT)/rtl/,pc386_rate.sv pc386_io.sv pc386_ram.sv \
	pc386_dispi.sv pc386_vga.sv pc386_vga_scanout.sv) $(PC286_AT)/sim/vga_replay_top.sv
PC286_BOARD_RTL := $(PC286)/rtl/pc286_neat_io.sv $(PC286)/rtl/pc286_neat_refresh.sv \
	$(addprefix $(PC286_AT)/rtl/,pc386_rate.sv pc386_pic.sv \
	pc386_sysctl.sv pc386_kbc.sv pc386_rtc.sv pc386_ram.sv pc386_ata.sv)

.PHONY: sim-fes-pc286 sim-fes-pc286-native sim-fes-pc286-fabric sim-fes-pc286-at-bus sim-fes-pc286-at-dos sim-fes-pc286-at-fixed sim-fes-pc286-speaker sim-fes-pc286-at sim-fes-pc286-game pc286-test-rom pc286-at-build pc286-at-bus-build
sim-fes-pc286: sim-fes-pc286-native sim-fes-pc286-speaker
	$(PYTHON) -B $(PC286)/sim/test_lute_trace.py
	$(PYTHON) -B $(PC286)/sim/reference/test_idle_clocks.py

.PHONY: pc286-probes
pc286-probes:
	mkdir -p $(PC286_NATIVE_BUILD)
	$(AS) --32 -o $(PC286_NATIVE_BUILD)/warm286.o $(PC286)/sim/warm286.S
	$(AS) --32 --defsym LUTE286=1 -o $(PC286_NATIVE_BUILD)/lute286.o $(PC286)/sim/warm286.S
	$(AS) --32 -o $(PC286_NATIVE_BUILD)/xms286.o $(PC286)/sim/xms286.S
	$(AS) --32 -I$(PC286)/sim -o $(PC286_NATIVE_BUILD)/frame286.o $(PC286)/sim/frame286.S
	$(LD) -m elf_i386 -Ttext=0x100 --oformat=binary -o $(PC286_NATIVE_BUILD)/WARM286.COM $(PC286_NATIVE_BUILD)/warm286.o
	$(LD) -m elf_i386 -Ttext=0x100 --oformat=binary -o $(PC286_NATIVE_BUILD)/LUTE286.COM $(PC286_NATIVE_BUILD)/lute286.o
	$(LD) -m elf_i386 -Ttext=0x100 --oformat=binary -o $(PC286_NATIVE_BUILD)/XMS286.COM $(PC286_NATIVE_BUILD)/xms286.o
	$(LD) -m elf_i386 -Ttext=0x100 --oformat=binary -o $(PC286_NATIVE_BUILD)/FRAME286.COM $(PC286_NATIVE_BUILD)/frame286.o

pc286-test-rom:
	mkdir -p $(PC286_NATIVE_BUILD)
	$(AS) --32 -o $(PC286_NATIVE_BUILD)/bootstrap.o $(PC286)/sim/bootstrap.S
	objcopy -O binary -j .text $(PC286_NATIVE_BUILD)/bootstrap.o $(PC286_NATIVE_BUILD)/bootstrap.bin
	mcopy -o -i $(PC286_FLOPPY) ::KERNEL.SYS $(PC286_NATIVE_BUILD)/kernel.sys

.PHONY: sim-fes-pc286-memory sim-fes-pc286-memory-path
sim-fes-pc286-memory: sim-fes-pc286-memory-path
	mkdir -p $(PC286_NATIVE_BUILD)/memory
	$(VERILATOR) --cc --exe --build -Wall --top-module pc286_memory \
		--Mdir $(PC286_NATIVE_BUILD)/memory $(VERILATOR_WAIVERS) \
		-GROM_HEX='"test.hex"' $(PC286_AT)/rtl/pc386_rom.sv $(PC286)/rtl/pc286_memory.sv \
		$(abspath $(PC286)/sim/memory_tb.cpp)
	printf '@0000 1234\n@0800 abcd\n@17ff 0\n' >$(PC286_NATIVE_BUILD)/memory/test.hex
	cd $(PC286_NATIVE_BUILD)/memory && ./Vpc286_memory

sim-fes-pc286-memory-path:
	mkdir -p $(PC286_NATIVE_BUILD)/memory-path
	$(VERILATOR) --cc --exe --build -Wall --top-module pc286_memory_path_tb \
		--Mdir $(PC286_NATIVE_BUILD)/memory-path $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt \
		$(if $(VERILATOR_PROCASSINIT),$(PC286_AT)/sim/pc386_verilator_5054.vlt $(PC286)/sim/pc286_verilator_5054.vlt) \
		$(PC286_NATIVE_RTL) $(PC286_AT)/rtl/pc386_rate.sv $(PC286_AT)/rtl/pc386_rom.sv \
		$(PC286)/rtl/pc286_native_cpu.sv $(PC286)/rtl/pc286_at_bus.sv $(PC286)/rtl/pc286_memory.sv \
		$(PC286)/sim/pc286_memory_path_tb.sv $(abspath $(PC286)/sim/pc286_memory_path_tb.cpp)
	printf '@17ff\n000000000000000000000000000100ea\n' >$(PC286_NATIVE_BUILD)/memory-path/test.hex
	cd $(PC286_NATIVE_BUILD)/memory-path && ./Vpc286_memory_path_tb

PC286_SHUTDOWN := $(PC286_NATIVE_BUILD)/shutdown
.PHONY: sim-fes-pc286-shutdown
sim-fes-pc286-shutdown:
	mkdir -p $(PC286_SHUTDOWN)
	$(AS) --32 -I$(PC286)/sim --defsym PC286_ATA_DOS=1 --defsym PC286_ATA_FIXED=1 --defsym PC286_XMS=1 \
		--defsym PC286_ATA_WRITE=1 --defsym PC286_SCREEN=1 --defsym PC286_PROTECTED_RETURN=1 \
		-o $(PC286_SHUTDOWN)/bios.o $(PC286)/sim/bootstrap.S
	$(AS) --32 -o $(PC286_SHUTDOWN)/guest.o $(PC286)/sim/shutdown286.S
	objcopy -O verilog -j .text $(PC286_SHUTDOWN)/bios.o $(PC286_SHUTDOWN)/bios.hex
	objcopy -O verilog -j .text $(PC286_SHUTDOWN)/guest.o $(PC286_SHUTDOWN)/guest.hex
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module native_shutdown_tb \
		--Mdir $(PC286_SHUTDOWN) $(VERILATOR_WAIVERS) \
		$(PC286_NATIVE_RTL) $(PC286_AT)/rtl/pc386_rate.sv $(PC286)/rtl/pc286_native_cpu.sv \
		$(PC286)/rtl/pc286_at_bus.sv $(PC286)/sim/native_shutdown_tb.sv $(PC286_LOCKSTEP)
	cd $(PC286_SHUTDOWN) && ./Vnative_shutdown_tb

.PHONY: sim-fes-pc286-protected
sim-fes-pc286-protected: sim-fes-pc286-shutdown
	mkdir -p $(PC286_NATIVE_BUILD)/protected
	$(VERILATOR) --cc --exe --build -Wall --top-module fes_286 "-GPROTECTED_ENTRY=1'b1" \
		--Mdir $(PC286_NATIVE_BUILD)/protected $(VERILATOR_WAIVERS) \
		$(PC286_NATIVE_RTL) $(abspath $(PC286)/sim/native_tb.cpp)
	$(PC286_NATIVE_BUILD)/protected/Vfes_286 --protected-entry

# Run the same real-mode captures on the default and experimental CPUs.
define pc286_native_replay
	$(1) --mov-sample $(PC286)/sim/reference/harris-mov.tsv
	$(1) --dos-sample $(PC286)/sim/reference/harris-dos.tsv
	$(1) --port-sample $(PC286)/sim/reference/harris-ports.tsv
	$(1) --branch-sample $(PC286)/sim/reference/harris-branches.tsv
	$(1) $(2) $(PC286_REFERENCE) $(3) \
		$(PC286_NATIVE_BUILD)/bootstrap.bin $(PC286_NATIVE_BUILD)/kernel.sys
endef

# Boot the same pinned FreeDOS kernel, then enter protected mode from a
# relocated .COM program. Never write the source floppy.
.PHONY: sim-fes-pc286-protected-dos
sim-fes-pc286-protected-dos: sim-fes-pc286-protected pc286-test-rom
	$(AS) --32 -o $(PC286_NATIVE_BUILD)/protected/pm.o $(PC286)/sim/pm286.S
	$(LD) -m elf_i386 -Ttext=0x100 --oformat=binary -o $(PC286_NATIVE_BUILD)/protected/PM.COM $(PC286_NATIVE_BUILD)/protected/pm.o
	cp $(PC286_FLOPPY) $(PC286_NATIVE_BUILD)/protected/pm.img
	mcopy -o -i $(PC286_NATIVE_BUILD)/protected/pm.img $(PC286_NATIVE_BUILD)/protected/PM.COM ::PM.COM
	$(call pc286_native_replay,$(PC286_NATIVE_BUILD)/protected/Vfes_286,--protected-dos,$(PC286_NATIVE_BUILD)/protected/pm.img)

sim-fes-pc286-native: sim-fes-pc286-protected-dos sim-fes-pc286-fabric sim-fes-pc286-at-slow-ata sim-fes-pc286-refresh sim-fes-pc286-memory
	mkdir -p $(PC286_NATIVE_BUILD)/obj
	$(VERILATOR) --cc --exe --build -Wall --top-module fes_286 \
		--Mdir $(PC286_NATIVE_BUILD)/obj $(VERILATOR_WAIVERS) \
		$(PC286_NATIVE_RTL) \
		$(abspath $(PC286)/sim/native_tb.cpp)
	$(call pc286_native_replay,$(PC286_NATIVE_BUILD)/obj/Vfes_286,,$(PC286_FLOPPY))

sim-fes-pc286-fabric:
	mkdir -p $(PC286_NATIVE_BUILD)/fabric
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module native_fabric_tb \
		--Mdir $(PC286_NATIVE_BUILD)/fabric $(VERILATOR_WAIVERS) \
		$(PC286_NATIVE_RTL) $(PC286_AT)/rtl/pc386_rate.sv $(PC286)/rtl/pc286_native_cpu.sv \
		$(PC286)/sim/native_fabric_tb.sv $(PC286_LOCKSTEP)
	$(PC286_NATIVE_BUILD)/fabric/Vnative_fabric_tb

pc286-at-bus-build:
	mkdir -p $(PC286_NATIVE_BUILD)/at-bus
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module native_at_bus_tb \
		--Mdir $(PC286_NATIVE_BUILD)/at-bus $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt -I$(PC286)/sim -Icores/fes-common/generated -I$(PC286_PIT) -I$(PC286_PIC) \
		$(if $(VERILATOR_PROCASSINIT),$(PC286_AT)/sim/pc386_verilator_5054.vlt) \
		$(wildcard $(PC286_PIT)/KF8253*.sv) $(wildcard $(PC286_PIC)/KF8259*.sv) \
		$(PC286_BOARD_RTL) $(PC286)/rtl/pc286_at.sv \
		$(PC286_NATIVE_RTL) $(PC286)/rtl/pc286_native_cpu.sv $(PC286)/rtl/pc286_at_bus.sv \
		$(PC286)/sim/native_at_bus_tb.sv $(PC286_LOCKSTEP)

.PHONY: sim-fes-pc286-refresh
sim-fes-pc286-refresh: pc286-at-bus-build
	$(AS) --32 -I$(PC286)/sim -o $(PC286_NATIVE_BUILD)/at-bus/refresh.o $(PC286)/sim/refresh.S
	objcopy -O verilog -j .text $(PC286_NATIVE_BUILD)/at-bus/refresh.o $(PC286_NATIVE_BUILD)/at-bus/refresh.hex
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +refresh \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/refresh.hex)" $(PC286_REFRESH_ARGS)
ifeq ($(strip $(PC286_REFRESH_ARGS)),)
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +refresh \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/refresh.hex)" +step=2620 +first=460 +last=495 +queued
endif

sim-fes-pc286-at-bus: pc286-at-bus-build
	$(AS) --32 -I$(PC286)/sim -o $(PC286_NATIVE_BUILD)/at-bus/boot.o $(PC286)/sim/at_bus_boot.S
	objcopy -O verilog -j .text $(PC286_NATIVE_BUILD)/at-bus/boot.o $(PC286_NATIVE_BUILD)/at-bus/boot.hex
	objcopy -O verilog -j .ata_boot $(PC286_NATIVE_BUILD)/at-bus/boot.o $(PC286_NATIVE_BUILD)/at-bus/disk.hex
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/boot.hex)" "+disk=$(abspath $(PC286_NATIVE_BUILD)/at-bus/disk.hex)"
	$(AS) --32 -I$(PC286)/sim --defsym PC286_ATA_WRITE=1 -o $(PC286_NATIVE_BUILD)/at-bus/write.o $(PC286)/sim/at_bus_boot.S
	objcopy -O verilog -j .text $(PC286_NATIVE_BUILD)/at-bus/write.o $(PC286_NATIVE_BUILD)/at-bus/write.hex
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +writeata \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/write.hex)" "+disk=$(abspath $(PC286_NATIVE_BUILD)/at-bus/disk.hex)"

.PHONY: sim-fes-pc286-at-slow-ata
sim-fes-pc286-at-slow-ata: sim-fes-pc286-at-bus
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +slowata \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/boot.hex)" "+disk=$(abspath $(PC286_NATIVE_BUILD)/at-bus/disk.hex)"

.PHONY: sim-fes-pc286-at-timeout
sim-fes-pc286-at-timeout: sim-fes-pc286-at-bus
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +timeoutata \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/boot.hex)" "+disk=$(abspath $(PC286_NATIVE_BUILD)/at-bus/disk.hex)"

sim-fes-pc286-at-dos: pc286-test-rom pc286-at-bus-build
	$(AS) --32 -I$(PC286)/sim --defsym PC286_ATA_DOS=1 -o $(PC286_NATIVE_BUILD)/at-bus/dos.o $(PC286)/sim/bootstrap.S
	objcopy -O verilog -j .text --change-addresses 0xf0000 $(PC286_NATIVE_BUILD)/at-bus/dos.o $(PC286_NATIVE_BUILD)/at-bus/dos.hex
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +freedos \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/dos.hex)" "+disk=$(abspath $(PC286_FLOPPY))" \
		"+kernel=$(abspath $(PC286_NATIVE_BUILD)/kernel.sys)"

sim-fes-pc286-at-fixed: pc286-test-rom pc286-at-bus-build
	$(PYTHON) $(PC286)/sim/build_fixed.py --download --output $(PC286_NATIVE_BUILD)/at-bus/fixed.img
	$(AS) --32 -I$(PC286)/sim --defsym PC286_ATA_DOS=1 --defsym PC286_ATA_FIXED=1 \
		-o $(PC286_NATIVE_BUILD)/at-bus/fixed.o $(PC286)/sim/bootstrap.S
	objcopy -O verilog -j .text --change-addresses 0xf0000 $(PC286_NATIVE_BUILD)/at-bus/fixed.o $(PC286_NATIVE_BUILD)/at-bus/fixed.hex
	$(PC286_NATIVE_BUILD)/at-bus/Vnative_at_bus_tb +freedos +fixed \
		"+rom=$(abspath $(PC286_NATIVE_BUILD)/at-bus/fixed.hex)" "+disk=$(abspath $(PC286_NATIVE_BUILD)/at-bus/fixed.img)" \
		"+kernel=$(abspath $(PC286_NATIVE_BUILD)/kernel.sys)"

PC286_VIDEO_BUILD := $(PC286_NATIVE_BUILD)/video
PC286_AT_CLOCKS ?= 379_000_000
export PC286_AT_PROGRAM PC286_AT_INBOX PC286_AT_SAVE
.PHONY: pc286-at-firmware pc286-at-image pc286-video-model pc286-video-build sim-fes-pc286-at-video sim-fes-pc286-at-game
# The FES AT/286 ROM is assembled on demand and uses the default FES VGA/286 ROM.
PC286_FES_BIOS_BUILD := $(PC286_NATIVE_BUILD)/fes-at286
.PHONY: pc286-fes-bios sim-fes-pc286-fes-bios
pc286-fes-bios:
	mkdir -p $(PC286_FES_BIOS_BUILD)
	$(AS) --32 -I$(PC286)/sim -I$(PC286)/firmware/fes_at286 \
		--defsym PC286_ATA_DOS=1 --defsym PC286_ATA_FIXED=1 --defsym PC286_XMS=1 \
		--defsym PC286_ATA_WRITE=1 --defsym PC286_SCREEN=1 --defsym PC286_FES_BIOS=1 \
		--defsym PC286_AT_SYSTEM=1 --defsym PC286_PROTECTED_RETURN=1 \
		-o $(PC286_FES_BIOS_BUILD)/bios.o $(PC286)/sim/bootstrap.S
	objcopy -O binary -j .text $(PC286_FES_BIOS_BUILD)/bios.o $(PC286_FES_BIOS_BUILD)/bios.bin

sim-fes-pc286-fes-bios: pc286-fes-bios pc286-video-build pc286-at-image
	cp $(PC286_VIDEO_BUILD)/vgabios.bin $(PC286_FES_BIOS_BUILD)/vgabios.bin
	$(PC286_VIDEO_BUILD)/obj/Vnative_board $(PC286_FES_BIOS_BUILD) $(PC286_VIDEO_BUILD)/video.img --fes-bios

PC286_FES_VGA_BUILD := $(PC286_NATIVE_BUILD)/fes-vga286
.PHONY: pc286-fes-vga sim-fes-pc286-fes-vga
pc286-fes-vga:
	mkdir -p $(PC286_FES_VGA_BUILD)
	$(PYTHON) scripts/build_pc286_vgabios.py --download --output $(PC286_FES_VGA_BUILD)/vgabios.bin

sim-fes-pc286-fes-vga: pc286-fes-vga pc286-fes-bios pc286-board-firmware pc286-video-model pc286-at-image
	cp $(PC286_FES_BIOS_BUILD)/bios.bin $(PC286_FES_VGA_BUILD)/bios.bin
	cp $(PC286_VIDEO_BUILD)/video.img $(PC286_FES_VGA_BUILD)/video.img
	$(AS) --32 -I$(PC286)/sim --defsym PC286_FES_VGA=1 -o $(PC286_FES_VGA_BUILD)/at_video.o $(PC286)/sim/at_video.S
	objcopy -O binary -j .text $(PC286_FES_VGA_BUILD)/at_video.o $(PC286_FES_VGA_BUILD)/atvga.com
	mcopy -o -i $(PC286_FES_VGA_BUILD)/video.img@@32256 $(PC286_FES_VGA_BUILD)/atvga.com ::ATVGA.COM
	$(PC286_VIDEO_BUILD)/obj/Vnative_board $(PC286_FES_VGA_BUILD) $(PC286_FES_VGA_BUILD)/video.img --fes-bios
	cmp $(PC286_BOARD_FW)/bios.bin $(PC286_FES_VGA_BUILD)/bios.bin
	cmp $(PC286_BOARD_FW)/vgabios.bin $(PC286_FES_VGA_BUILD)/vgabios.bin
	$(PC286_VIDEO_BUILD)/obj/Vnative_board $(PC286_BOARD_FW) $(PC286_FES_VGA_BUILD)/video.img --board-bios

pc286-at-firmware:
	mkdir -p $(PC286_VIDEO_BUILD)
	$(PYTHON) scripts/build_pc286_vgabios.py --download --output $(PC286_VIDEO_BUILD)/vgabios.bin
	$(AS) --32 -I$(PC286)/sim --defsym PC286_ATA_DOS=1 --defsym PC286_ATA_FIXED=1 --defsym PC286_XMS=1 --defsym PC286_ATA_WRITE=1 \
		-o $(PC286_VIDEO_BUILD)/bios.o $(PC286)/sim/bootstrap.S
	objcopy -O binary -j .text $(PC286_VIDEO_BUILD)/bios.o $(PC286_VIDEO_BUILD)/bios.bin

pc286-video-build: pc286-at-firmware pc286-video-model

pc286-video-model:
	mkdir -p $(PC286_VIDEO_BUILD)
	$(VERILATOR) --cc --exe --build -O3 -MAKEFLAGS 'OPT_FAST=-O3 OPT_GLOBAL=-O3' -Wall --top-module native_board \
		--Mdir $(PC286_VIDEO_BUILD)/obj $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt -Icores/fes-common/generated -I$(PC286_PIT) -I$(PC286_PIC) \
		$(if $(VERILATOR_PROCASSINIT),$(PC286_AT)/sim/pc386_verilator_5054.vlt) \
		-CFLAGS "-I$(abspath $(PC286_AT)/sim)" \
		$(wildcard $(PC286_PIT)/KF8253*.sv) $(wildcard $(PC286_PIC)/KF8259*.sv) \
		$(PC286_BOARD_RTL) $(PC286_AT)/rtl/pc386_vga.sv $(PC286_AT)/rtl/pc386_vga_scanout.sv \
		$(PC286_NATIVE_RTL) $(PC286)/rtl/pc286_native_cpu.sv $(PC286)/rtl/pc286_at_bus.sv \
		$(PC286)/rtl/pc286_at.sv $(PC286)/rtl/pc286_vga.sv $(PC286)/rtl/pc286_machine.sv \
		$(PC286)/sim/native_board.sv $(abspath $(PC286)/sim/native_board.cpp)

pc286-at-image:
	mkdir -p $(PC286_VIDEO_BUILD)
	$(PYTHON) $(PC286)/sim/build_fixed.py --download --output $(PC286_VIDEO_BUILD)/video.img
	$(AS) --32 -I$(PC286)/sim -o $(PC286_VIDEO_BUILD)/at_video.o $(PC286)/sim/at_video.S
	objcopy -O binary -j .text $(PC286_VIDEO_BUILD)/at_video.o $(PC286_VIDEO_BUILD)/atvga.com
	mcopy -i $(PC286_VIDEO_BUILD)/video.img@@32256 $(PC286_VIDEO_BUILD)/atvga.com ::ATVGA.COM

sim-fes-pc286-at-video: pc286-video-build pc286-at-image
	$(PC286_VIDEO_BUILD)/obj/Vnative_board $(PC286_VIDEO_BUILD) $(PC286_VIDEO_BUILD)/video.img

# The board runs the VGA BIOS at POST. The CPU timing fixtures keep their
# independent E9h console so they do not depend on VGA emulation.
PC286_BOARD_FW := $(PC286_NATIVE_BUILD)/board
.PHONY: pc286-board-firmware pc286-dos-disk
pc286-board-firmware:
	mkdir -p $(PC286_BOARD_FW)
	$(PYTHON) scripts/build_pc286_vgabios.py --download --output $(PC286_BOARD_FW)/vgabios.bin
	$(AS) --32 -I$(PC286)/sim -I$(PC286)/firmware/fes_at286 \
		--defsym PC286_ATA_DOS=1 --defsym PC286_ATA_FIXED=1 --defsym PC286_XMS=1 \
		--defsym PC286_ATA_WRITE=1 --defsym PC286_SCREEN=1 --defsym PC286_FES_BIOS=1 \
		--defsym PC286_AT_SYSTEM=1 --defsym PC286_PROTECTED_RETURN=1 \
		-o $(PC286_BOARD_FW)/bios.o $(PC286)/sim/bootstrap.S
	objcopy -O binary -j .text $(PC286_BOARD_FW)/bios.o $(PC286_BOARD_FW)/bios.bin

PC286_DOS_DISK ?= $(PC286_NATIVE_BUILD)/pc286.img
pc286-dos-disk: pc286-probes
	@test ! -e "$(PC286_DOS_DISK)" || { echo "Disk already exists. Choose another PC286_DOS_DISK." >&2; exit 1; }
	$(PYTHON) $(PC286)/sim/build_fixed.py --download --output "$(PC286_DOS_DISK)"
	mcopy -i "$(PC286_DOS_DISK)@@32256" $(PC286_NATIVE_BUILD)/LUTE286.COM $(PC286_NATIVE_BUILD)/WARM286.COM ::

.PHONY: build-fes-pc286
build-fes-pc286:
	$(SHARED_MAKE_ENV)$(PYTHON) -B scripts/build_fes_pc286_quartus.py$(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE), --cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",) $(PC286_BUILD_ARGS)

PC286_YOSYS ?= yosys
PC286_PROJECT ?= build/pc286-de10
PC286_QUARTUS_SH ?= quartus_sh
PC286_PIPELINE_RTL := $(PC286)/sim/pc286_step.vlt $(PC286)/rtl/pc286_pipeline.sv
.PHONY: pc286-de10-project pc286-de10-timing sim-fes-pc286-system
pc286-de10-project: pc286-board-firmware
	$(PYTHON) -B scripts/pc286_diagnostic.py --firmware $(PC286_BOARD_FW) \
		--project "$(PC286_PROJECT)" --yosys "$(PC286_YOSYS)"

.PHONY: pc286-de10-lockstep pc286-check-step
pc286-de10-lockstep: pc286-de10-project
	$(MAKE) pc286-check-step

pc286-check-step:
	$(MAKE) sim-fes-pc286-fabric sim-fes-pc286-at-bus sim-fes-pc286-refresh sim-fes-pc286-shutdown \
		PC286_NATIVE_BUILD="$(abspath $(PC286_PROJECT))/lockstep" \
		PC286_LOCKSTEP="-j 4 -DPC286_CHECK_PROTECTED $(PC286_PIPELINE_RTL) $(PC286)/sim/pc286_lockstep.sv $(abspath $(PC286_PROJECT))/pc286_step.v"

pc286-de10-timing: pc286-de10-lockstep
	cd "$(PC286_PROJECT)" && $(PYTHON) -B "$(abspath scripts/quartus_jobs.py)" run --edition lite \
		--stay --cap-minutes 45 --label pc286-de10-diagnostic -- "$(PC286_QUARTUS_SH)" --flow compile top
	$(PYTHON) -B scripts/pc286_diagnostic.py --check-timing "$(PC286_PROJECT)/output_files/top.sta.rpt"

define pc286_system_model
	$(VERILATOR) --cc --exe --build -O3 -MAKEFLAGS 'OPT_FAST=-O3 OPT_GLOBAL=-O3' -Wall --top-module pc286_system_tb \
		--Mdir $(1) $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt -Icores/fes-common/generated -I$(PC286_PIT) -I$(PC286_PIC) \
		$(if $(VERILATOR_PROCASSINIT),$(PC286_AT)/sim/pc386_verilator_5054.vlt $(PC286)/sim/pc286_verilator_5054.vlt) \
		$(3) \
		-CFLAGS "-I$(abspath $(PC286_AT)/sim)" -f $(2) \
		$(PC286)/sim/pc286_system_tb.sv $(abspath $(PC286)/sim/pc286_system_tb.cpp)
endef

sim-fes-pc286-system: pc286-board-firmware pc286-at-image
	$(PYTHON) -B scripts/pc286_diagnostic.py --firmware $(PC286_BOARD_FW) --file-list $(PC286_VIDEO_BUILD)/system.f
	$(call pc286_system_model,$(PC286_NATIVE_BUILD)/system,$(PC286_VIDEO_BUILD)/system.f,"-GPROTECTED_ENTRY=1'b1" $(if $(PC286_SYSTEM_STEP),-j 4 -DPC286_PIPELINE $(PC286_PIPELINE_RTL) $(abspath $(PC286_SYSTEM_STEP))))
	$(PC286_NATIVE_BUILD)/system/Vpc286_system_tb $(PC286_VIDEO_BUILD)/video.img

# A separate working directory keeps the test ROM away from board builds.
PC286_PM_SYSTEM := $(PC286_NATIVE_BUILD)/protected-system
.PHONY: pc286-protected-system-build sim-fes-pc286-protected-system
pc286-protected-system-build: pc286-board-firmware
	mkdir -p $(PC286_PM_SYSTEM)
	cp $(PC286_BOARD_FW)/bios.bin $(PC286_BOARD_FW)/vgabios.bin $(PC286_PM_SYSTEM)/
	$(PYTHON) -B scripts/pc286_diagnostic.py --protected-system --firmware $(PC286_PM_SYSTEM) --file-list $(PC286_PM_SYSTEM)/system.f
	$(call pc286_system_model,$(PC286_PM_SYSTEM)/obj,$(PC286_PM_SYSTEM)/system.f,"-GPROTECTED_ENTRY=1'b1")

sim-fes-pc286-protected-system: pc286-protected-system-build
	$(PYTHON) $(PC286)/sim/build_fixed.py --download --output $(PC286_PM_SYSTEM)/video.img
	$(AS) --32 -I$(PC286)/sim --defsym PC286_AT_SYSTEM=1 -o $(PC286_PM_SYSTEM)/at_video.o $(PC286)/sim/at_video.S
	objcopy -O binary -j .text $(PC286_PM_SYSTEM)/at_video.o $(PC286_PM_SYSTEM)/atvga.com
	mcopy -i $(PC286_PM_SYSTEM)/video.img@@32256 $(PC286_PM_SYSTEM)/atvga.com ::ATVGA.COM
	cd $(PC286_PM_SYSTEM) && obj/Vpc286_system_tb video.img

sim-fes-pc286-at-game: pc286-video-build
	test -n "$(PC286_GAME_DISK)" && test -r "$(PC286_GAME_DISK)"
	$(PC286_VIDEO_BUILD)/obj/Vnative_board $(PC286_VIDEO_BUILD) "$(PC286_GAME_DISK)" \
		"$(subst _,,$(PC286_AT_CLOCKS))" "$(PC286_AT_KEYS)"

pc286-at-build: pc286-test-rom
	mkdir -p $(PC286_GAME_BUILD)/obj $(PC286_GAME_BUILD)/vga $(PC286_GAME_BUILD)/audio
	$(PYTHON) scripts/build_pc286_vgabios.py --download --output $(PC286_VGA_ROM)
	$(VERILATOR) --cc --build -Wall -Wno-UNUSEDSIGNAL -Wno-DECLFILENAME --top-module vga_replay_top \
		--Mdir $(PC286_GAME_BUILD)/vga $(VERILATOR_WAIVERS) $(PC286_AT)/sim/pc386.vlt $(PC286_VGA_RTL)
	$(VERILATOR) --cc --build -Wall --top-module native_at_audio \
		--Mdir $(PC286_GAME_BUILD)/audio $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt -Icores/fes-common/generated -I$(PC286_PIT) -I$(PC286_PIC) \
		$(PC286_AT)/rtl/pc386_rate.sv $(PC286_AT)/rtl/pc386_io.sv $(PC286_AT)/rtl/pc386_sysctl.sv $(PC286_AT)/rtl/pc386_pic.sv \
		$(PC286_AT)/rtl/pc386_kbc.sv \
		$(PC286_PIT)/KF8253.sv $(PC286_PIT)/KF8253_Control_Logic.sv $(PC286_PIT)/KF8253_Counter.sv \
		$(wildcard $(PC286_PIC)/KF8259*.sv) \
		$(PC286)/sim/native_at_audio.sv
	$(VERILATOR) --cc --exe --build -Wall --top-module fes_286 \
		--Mdir $(PC286_GAME_BUILD)/obj $(VERILATOR_WAIVERS) \
		-CFLAGS "-I$(abspath $(PC286_GAME_BUILD)/vga) -I$(abspath $(PC286_GAME_BUILD)/audio) -I$(abspath $(PC286_AT)/sim) -DFES_PC286_VGA" \
		-LDFLAGS "$(abspath $(PC286_GAME_BUILD)/vga/Vvga_replay_top__ALL.a) $(abspath $(PC286_GAME_BUILD)/audio/Vnative_at_audio__ALL.a)" \
		$(PC286_NATIVE_RTL) $(abspath $(PC286)/sim/native_tb.cpp)

sim-fes-pc286-at: pc286-at-build
	$(PC286_GAME_BUILD)/obj/Vfes_286 $(PC286_REFERENCE) $(PC286_FLOPPY) \
		$(PC286_NATIVE_BUILD)/bootstrap.bin $(PC286_NATIVE_BUILD)/kernel.sys $(PC286_VGA_ROM)

sim-fes-pc286-game: pc286-at-build
	test -n "$(PC286_GAME_DISK)" && test -r "$(PC286_GAME_DISK)"
	rm -f $(PC286_GAME_BUILD)/last-frame.ppm $(PC286_GAME_BUILD)/speaker.csv
	$(PC286_GAME_BUILD)/obj/Vfes_286 $(PC286_REFERENCE) $(PC286_FLOPPY) \
		$(PC286_NATIVE_BUILD)/bootstrap.bin $(PC286_NATIVE_BUILD)/kernel.sys \
		"$(PC286_GAME_DISK)" $(PC286_VGA_ROM) $(PC286_GAME_BUILD)/last-frame.ppm $(PC286_GAME_BUILD)/speaker.csv \
		"$(subst _,,$(PC286_GAME_CLOCKS))" $(if $(PC286_GAME_KEYS),"$(PC286_GAME_KEYS)")

sim-fes-pc286-speaker:
	mkdir -p $(PC286_BUILD)
	$(AS) --32 -o $(PC286_BUILD)/speaker.o $(PC286)/sim/speaker.S
	objcopy -O verilog -j .text $(PC286_BUILD)/speaker.o $(PC286_BUILD)/speaker.hex
	rm -f $(PC286_BUILD)/speaker.csv
	$(VERILATOR) --binary --timing --assert -Wall --top-module speaker_tb \
		--Mdir $(PC286_BUILD)/obj $(VERILATOR_WAIVERS) \
		$(PC286_AT)/sim/pc386.vlt $(PC286)/sim/pc286.vlt -I$(PC286_PIT) \
		$(wildcard $(PC286_SPK)/microcode/generated/*.sv) $(PC286_PKG) \
		$(filter-out $(PC286_PKG),$(wildcard $(PC286_SPK)/rtl/*.sv)) \
		$(wildcard $(PC286_SPK)/rtl/timing/*.sv $(PC286_SPK)/rtl/timed/*.sv) \
		$(PC286_AT)/rtl/pc386_rate.sv $(PC286_AT)/rtl/pc386_io.sv $(PC286_AT)/rtl/pc386_sysctl.sv \
		$(PC286_PIT)/KF8253.sv $(PC286_PIT)/KF8253_Control_Logic.sv $(PC286_PIT)/KF8253_Counter.sv \
		$(PC286)/rtl/pc286_cpu.sv $(PC286)/sim/speaker_tb.sv
	cd $(PC286_BUILD) && ./obj/Vspeaker_tb

.PHONY: sim-fes-pc386 sim-fes-pc386-boot sim-fes-pc386-fesenv sim-fes-pc386-mem sim-fes-pc386-a20 sim-fes-pc386-c2xx sim-fes-pc386-wait sim-fes-pc386-scroll sim-fes-pc386-speaker sim-fes-pc386-cpu-profile sim-fes-pc386-sound sim-fes-pc386-vga sim-fes-pc386-vbe sim-fes-pc386-system synth-fes-pc386
sim-fes-pc386:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite devices --verilator "$(VERILATOR)"
	$(PYTHON) scripts/sim_fes_pc386.py --suite storage --verilator "$(VERILATOR)"
	$(PYTHON) scripts/sim_fes_pc386.py --suite audio --verilator "$(VERILATOR)"
	$(PYTHON) scripts/sim_fes_pc386.py --suite opl2 --verilator "$(VERILATOR)"
	$(PYTHON) scripts/sim_fes_pc386.py --suite benches --verilator "$(VERILATOR)"

sim-fes-pc386-boot:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite boot --download --verilator "$(VERILATOR)"

sim-fes-pc386-fesenv:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite boot --image games --type 'set|' \
		--expect 'BLASTER=A220 I7 D1 H5 T6' --limit-seconds 10 --download --verilator "$(VERILATOR)"

sim-fes-pc386-mem:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite boot --image games --cpu oracle --type 'mem|' \
		--expect 'Largest executable program size' --limit-seconds 10 --download --verilator "$(VERILATOR)"

sim-fes-pc386-a20:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite a20 --download --verilator "$(VERILATOR)"

sim-fes-pc386-c2xx:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite c2xx --download --verilator "$(VERILATOR)"

sim-fes-pc386-wait:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite wait --download --verilator "$(VERILATOR)"

sim-fes-pc386-scroll:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite scroll --cpu oracle --download --verilator "$(VERILATOR)"

sim-fes-pc386-speaker:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite speaker --download --verilator "$(VERILATOR)"

sim-fes-pc386-cpu-profile:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite cpu-profile --download --verilator "$(VERILATOR)"

sim-fes-pc386-sound:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite sound --download --verilator "$(VERILATOR)"

sim-fes-pc386-vga:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite vga --download --verilator "$(VERILATOR)"

sim-fes-pc386-vbe:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite vbe --download --verilator "$(VERILATOR)"

sim-fes-pc386-system:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pc386.py --suite system --download --verilator "$(VERILATOR)"

synth-fes-pc386:
	@test -n "$(CACHE_ROOT)" || { echo 'Set CACHE_ROOT to the authenticated compiler cache'; exit 1; }
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/synth_fes_pc386.py --cache-root "$(CACHE_ROOT)"

.PHONY: synth-fes-pcxt-isa
synth-fes-pcxt-isa:
	@test -n "$(CACHE_ROOT)" || { echo 'Set CACHE_ROOT to the authenticated compiler cache'; exit 1; }
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/synth_fes_pcxt.py --cache-root "$(CACHE_ROOT)"

# Quartus DOS package; raw diagnostics and OSS advisory probes remain available.
PCXT_GPU_ROUTER ?= HIP
.PHONY: build-fes-pcxt-dos toolchain-fes-pcxt
toolchain-fes-pcxt:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-pcxt/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-pcxt") \
	FES_TOOLCHAIN_GPU_ROUTER="$(PCXT_GPU_ROUTER)" \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

build-fes-pcxt-dos:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_pcxt_quartus.py$(if $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE), --cache-root "$(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)",) $(PCXT_BUILD_ARGS)

# PR-tier smoke simulations (scripts/ci_simulations.py SMOKE_TARGETS): each
# proves boot or a few frames in a couple of minutes on a CI runner. The full
# targets above run in the nightly/manual regression; pushes use smoke.
.PHONY: sim-fes-zx81-smoke sim-fes-c64-smoke sim-fes-atari-st-smoke sim-fes-pcxt-smoke
# The ZX81 diagnostic needs no ROM; the BASIC benches run when FES_ZX81_ROM is set.
sim-fes-zx81-smoke: sim-fes-machine-model sim-fes-zx81-diagnostic sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-variants

sim-fes-atari-st-smoke: sim-fes-atari-st-machine

sim-fes-pcxt-smoke:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt.py --suite system --verilator "$(VERILATOR)"
