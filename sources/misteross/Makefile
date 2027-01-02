.DEFAULT_GOAL := help

EXP ?= 010_blinky
BUILD ?= oss
PYTHON ?= python3
VERILATOR ?= verilator
# On a listed build host, recipe lines that compile or run a Verilator sim
# take a slot of that host's pool. Other machines keep the default shell.
ifeq ($(origin FES_VERILATOR_MAKE_SHELL),undefined)
SHELL := $(CURDIR)/scripts/verilator_make_shell
endif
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
		"  toolchain-fes-pc386  Provision the pc386 toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  toolchain-fes-i386  Provision the i386 lock's shared slot, OFF lane, whose Verilator the i386 sims use (needs CACHE_ROOT)" \
		"  doctor     Report host, toolchain, optional Quartus, and hardware readiness" \
		"  doctor-strict  Require host and OSS readiness (Quartus/hardware optional)" \
		"  sim        Simulate an experiment with the Verilator lane" \
		"  sim-pong   Test the standalone Pong game logic (no board wrapper)" \
		"  sim-fes-application  Test shared application endpoints and I2S audio" \
		"  sim-fes-video-parts  Test direct and scanline video parts through the physical socket" \
		"  sim-fes-ramtest  Test the RAM tester against SDRAM and HPS DDR models, holds and identity" \
		"  sim-fes-sdram    Check the shared SDRAM controller at every board rate (-smoke: short set)" \
		"  build-fes-ramtest-100  Seal the OSS 100 MHz SDRAM and HPS DDR tester (GPU_ROUTER=HIP|CUDA, default HIP)" \
		"  toolchain-fes-ramtest  Provision the FES RAM Tester toolchain (per-core lock, GPU_ROUTER=HIP|CUDA)" \
		"  build-fes-ramtest-quartus  Quartus (cores/fes-ramtest/quartus.lock) SDRAM and HPS DDR tester at 100 MHz (RAMTEST_MHZ=50|120|133|143|167 for a sweep rate)" \
		"  sim-fes-splash  Test HDMI splash logo, motion and ADV7513 I2C board path" \
		"  build-fes-splash  Produce splash RBF + native-inputs provenance (OSS, not a play package)" \
		"  sim-fes-pong  Test the FES GP mailbox and fixed 720p Pong shell" \
		"  sim-fes-machine-model  Check a core refuses a model or memory size it does not have" \
		"  sim-fes-display-plane  Test the shared session-display blend, latency, raster lock and fault return" \
		"  sim-fes-6502  Check shared NMOS arithmetic and undocumented bus cycles" \
		"  sim-fes-z80  Test original NMOS and documented fast Z80 RTL" \
		"  sim-fes-m68000  Test the shared cycle-accurate 68000" \
		"  sim-fes-arm     Test the shared ARM and Thumb processor" \
		"  sim-fes-m68020  Test the shared 68EC020 and 68EC030" \
		"  sim-fes-m68882  Test the shared 68882 on the shared 68030" \
		"  sim-fes-fast68k Test the shared fast 680x0" \
		"  sim-fes-pcp5  Exercise the DE25 Pentium-class integer and x87 execution engine" \
		"  sim-fes-de25-x87  Check the standalone DE25 x87 arithmetic pipeline against host x87" \
		"  sim-fes-de25-combined  Run the DE25 client proof on the reference computer (native client only)" \
		"  sim-fes-de25-combined-full  Run the DE25 client proof on the reference computer with the native and AArch64 clients" \
		"  sim-fes-sh4  Test the Dreamcast SH-4 and Holly simulations" \
		"  sim-fes-aica-sdram  Test the Dreamcast wave RAM through the shared SDRAM controller" \
		"  sim-fes-i386  Run the 386 and 486SX CPU in lockstep with the pinned Bochs" \
		"  sim-fes-i386-smoke  The same suites with fewer random programs (the pull request tier)" \
		"  sim-fes-m68070  Test the original SCC68070 CPU and its on-chip units" \
		"  build-fes-pong  Seal FES Pong (CACHE_ROOT= for shared cache, GPU_ROUTER=HIP|CUDA, default HIP)" \
		"  sim-fes-computer-mailbox  Replay the fes.computer golden exchanges against the shared endpoint" \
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
		"  oss        Build an experiment with the open-source FPGA lane" \
		"  export-core-package  Seal a format-2 package directory and .fcore archive" \
		"  program    Explicit JTAG SRAM maintenance diagnostic" \
		"  clean      Remove generated output for an experiment" \
		"" \
		"Variables: EXP=010_blinky BUILD=oss PYTHON=python3" \
		"  CACHE_ROOT= optional shared toolchain cache root for build-fes-pong" \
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
_SHARED_LEGACY_SIM_GOALS := $(filter sim sim-pong sim-fes-pong sim-fes-zx81 sim-fes-zx81-smoke sim-fes-zx81-session sim-fes-display-plane sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save sim-fes-zx81-diagnostic sim-fes-zx81-bus sim-fes-zx81-expansion sim-fes-zx81-variants sim-fes-zx81-openrom sim-fes-zx80-openrom sim-fes-splash sim-fes-ramtest sim-fes-computer-mailbox sim-fes-c64 sim-fes-c64-% sim-fes-6502 sim-fes-6502-functional sim-fes-6502-vectors sim-fes-z80 sim-fes-spectrum sim-fes-spectrum-% sim-fes-atari-st sim-fes-atari-st-%,$(MAKECMDGOALS))
ifneq ($(strip $(_SHARED_LEGACY_SIM_GOALS)),)
$(error misteross: shared toolchain cache is unsupported for Make simulation targets; unset FES_TOOLCHAIN_CACHE_ROOT for the local simulation lane)
endif
endif

.PHONY: toolchain toolchain-fes toolchain-fes-menu toolchain-fes-pong toolchain-fes-i386 toolchain-fes-ramtest toolchain-prune toolchain-check doctor doctor-strict sim sim-pong sim-fes-pong sim-fes-splash build-fes-splash build-fes-pong oss export-core-package program clean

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

.PHONY: sim-fes-floppy
sim-fes-floppy:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/floppy test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-floppy"

.PHONY: sim-fes-m68020
sim-fes-m68020:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/m68020 test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-m68020"

.PHONY: sim-fes-m68882
sim-fes-m68882:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/m68882 test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-m68882"

.PHONY: sim-fes-fast68k
sim-fes-fast68k:
	$(require_local_sim)
	$(MAKE) -C cores/fes-common/sim/fast68k test VERILATOR="$(VERILATOR)" BUILD="$(CURDIR)/build/sim/fes-fast68k"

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

.PHONY: sim-fes-i386 sim-fes-i386-smoke
sim-fes-i386:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_i386.py --tier full --verilator "$(VERILATOR)"

sim-fes-i386-smoke:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_i386.py --tier smoke --verilator "$(VERILATOR)"

.PHONY: sim-fes-m68070
sim-fes-m68070:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_m68070.py --verilator "$(VERILATOR)"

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

.PHONY: sim-fes-de25-x87
sim-fes-de25-x87:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/x87/run.py --verilator "$(VERILATOR)"

# The DE25 combined client proof: the runtime's DE25 computer and PR control
# code against the reference computer's RTL. Pull requests that change its inputs run the native
# client; the nightly's full target adds the AArch64 client under QEMU (Ubuntu:
# g++-aarch64-linux-gnu qemu-user-static).
.PHONY: sim-fes-de25-combined sim-fes-de25-combined-full
sim-fes-de25-combined sim-fes-de25-combined-full:
	$(require_local_sim)
	rm -rf build/sim/$@
	$(PYTHON) boards/de25nano/reference-computer/proof.py --jobs 4 \
		$(if $(filter %-full,$@),,--native-only) --verilator "$(VERILATOR)" --output build/sim/$@

.PHONY: sim-fes-video-parts
sim-fes-video-parts:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_video_parts.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-display-plane
sim-fes-display-plane:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_display_plane.py --verilator "$(VERILATOR)"

VIDEO_VARIANT ?= direct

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

.PHONY: sim-fes-machine-model
sim-fes-machine-model:
	$(require_local_sim)
	@mkdir -p build/sim/fes-machine-model
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing -Wall $(VERILATOR_PROCASSINIT) \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-machine-model" \
		--top-module machine_model_tb cores/fes-common/rtl/fes_machine_model.sv \
		cores/fes-common/sim/machine_model_tb.sv
	@build/sim/fes-machine-model/Vmachine_model_tb

# The coherent output check of the shared audio output.
.PHONY: sim-fes-audio-output
sim-fes-audio-output:
	$(require_local_sim)
	@mkdir -p build/sim/fes-audio-output
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module fes_audio_output -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-audio-output" \
		cores/fes-common/rtl/fes_audio_output.v cores/fes-common/rtl/fes_audio_i2s.v \
		"$(CURDIR)/cores/fes-common/sim/audio_output_tb.cpp"
	@build/sim/fes-audio-output/Vfes_audio_output

.PHONY: sim-fes-computer-mailbox
sim-fes-computer-mailbox:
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
	@cp boards/de25nano/shared-rtl/generated/fes_de25_computer.vh build/sim/fes-de25-core-pilot/generated/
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
		boards/de25nano/shared-rtl/fes_de25_computer_transport.v \
		"$(CURDIR)/boards/de25nano/core_pilot/sim/core_pilot_tb.cpp"
	@build/sim/fes-de25-core-pilot/Vfes_de25_core_pilot_standard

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

.PHONY: toolchain-fes-ramtest
toolchain-fes-ramtest:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-ramtest/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-ramtest") \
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
