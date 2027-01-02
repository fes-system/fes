# PC family make targets: the PC/XT, 286, 386 and Pentium-class machines. The
# Makefile includes this file; paths are relative to sources/misteross.

.PHONY: toolchain-fes-pc386
toolchain-fes-pc386:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-pc386/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-pc386") \
	FES_TOOLCHAIN_GPU_ROUTER=$(if $(strip $(GPU_ROUTER)),$(GPU_ROUTER),HIP) \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: sim-fes-pcp5
sim-fes-pcp5:
	$(MAKE) -C cores/fes-pcp5 sim
	$(PYTHON) -m unittest discover -s boards/de25nano/pcp5 -p 'test_*.py'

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
		-CFLAGS "-I$(abspath $(PC286_AT)/sim) -I$(abspath cores/fes-common/sim/i386)" \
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
		-CFLAGS "-I$(abspath $(PC286_AT)/sim) -I$(abspath cores/fes-common/sim/i386)" -f $(2) \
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
		-CFLAGS "-I$(abspath $(PC286_GAME_BUILD)/vga) -I$(abspath $(PC286_GAME_BUILD)/audio) -I$(abspath $(PC286_AT)/sim) -I$(abspath cores/fes-common/sim/i386) -DFES_PC286_VGA" \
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
.PHONY: sim-fes-pcxt-smoke
sim-fes-pcxt-smoke:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_pcxt.py --suite system --verilator "$(VERILATOR)"
