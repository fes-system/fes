# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the FES 68882 together with the FES 68030. Run from anywhere: make -C <this directory> TARGET
#   test       all of the next four; needs only Verilator, a C++ compiler and Python
#   lint       Verilator lint, and a look if m68882_rom.sv may be out of date (with mpmath)
#   random     random instructions against model.py, under waits, port sizes, interrupts and DMA
#   faults     the same with bus errors and page faults, whose handlers use the FPU too
#   program    exceptions, state frames, traces and what the random programs leave out (fpu.S)
#   fresh      new random programs: make fresh SEED=7 COUNT=3000 FEW=600 (needs pip install mpmath and an m68k assembler)
#   microcode  writes ../../rtl/m68882/m68882_rom.sv again (needs mpmath)
#   images     builds images.tar.xz again (needs both)
VERILATOR ?= verilator
RTL := ../../rtl
BENCH := ../m68020
BUILD ?= build
JOBS ?= $(shell nproc)
CROSS ?= m68k-linux-gnu-
PYTHON ?= python3
SEED ?= 1
COUNT ?= 3000
FEW ?= 600
CPU := $(addprefix $(RTL)/m68020/, m68020_pkg.sv m68020_decode.sv m68020_alu.sv m68020_muldiv.sv m68020_bus.sv \
	m68030_bus.sv m68030_mmu.sv m68030_ram.sv m68030_clocks.sv m68020_fetch.sv m680x0.sv m68030.sv)
FPU := $(addprefix $(RTL)/m68882/, m68882_rom.sv m68882_engine.sv m68882.sv)
WARNINGS := -Wall -Wno-DECLFILENAME -Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM -Wno-PINCONNECTEMPTY
SIM := $(BUILD)/sim/Vfpu_system
IMAGES := $(BUILD)/images

.PHONY: test lint random faults program fresh microcode images
test: lint random faults program

lint:
	$(VERILATOR) --lint-only $(WARNINGS) --top-module m68882 $(RTL)/m68020/m68030_ram.sv $(FPU)
	@! $(PYTHON) -c 'import mpmath' 2> /dev/null || $(PYTHON) ucode.py --check

# Registers without a reset start with random values.
$(SIM): $(CPU) $(FPU) fpu_system.sv $(BENCH)/image_main.cpp $(BENCH)/mmu_model.h
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal -Wno-lint -Wno-style \
		--top-module fpu_system -CFLAGS '-std=c++17 -DCPU=Vfpu_system -DCPU_HEADER=\"Vfpu_system.h\" -DM68030 -DMMU -I$(abspath $(BENCH))' \
		-MAKEFLAGS "OPT_FAST=-O2" --Mdir $(BUILD)/sim $(CPU) $(FPU) fpu_system.sv $(abspath $(BENCH)/image_main.cpp) > $(BUILD)/sim.log || { tail -40 $(BUILD)/sim.log; exit 1; }

$(IMAGES)/random.bin: images.tar.xz
	@mkdir -p $(IMAGES)
	$(PYTHON) -m tarfile -e $< $(IMAGES)
	@touch $@

# Each line: IMAGE and the conditions.
define RANDOM
random --seed 1
random --cacr 0x3111 --sync --burst --irq --seed 2
random --slow-enable --ports --waits --irq --dma --seed 3
random --cacr 0x3111 --sync --burst --ports --waits --irq --dma --seed 4
endef
define FAULTS
few --faults $(IMAGES)/faults.bin --irq --seed 5
few --cacr 0x3111 --sync --burst --faults $(IMAGES)/faults.bin --ports --waits --irq --dma --seed 6
few --cacr 0x3111 --sync --burst --irq --mmu $(IMAGES)/paging.bin --seed 7
endef
define PROGRAM
fpu --seed 1
fpu --cacr 0x3111 --steady --seed 2
fpu --slow-enable --ports --waits --dma --seed 3
endef
export RANDOM FAULTS PROGRAM

# $(call conditions,LIST)
define conditions
	@echo "$$$(1)" | nl -w1 | xargs -P $(JOBS) -L 1 sh -c 'o=$(IMAGES)/$(1).$$0; i=$(IMAGES)/$$1; shift; \
		$(SIM) $$i.bin $$o.out --max 60000000 "$$@" > $$o.log || { echo "$$i $$*"; cat $$o.log; exit 255; }; \
		if [ -f $$i.expected ]; then $(PYTHON) compare.py $$o.out $$i.expected || exit 255; else tail -n 1 $$o.log; fi'
endef

random: $(SIM) $(IMAGES)/random.bin
	$(call conditions,RANDOM)

faults: $(SIM) $(IMAGES)/random.bin
	$(call conditions,FAULTS)

program: $(SIM) $(IMAGES)/random.bin
	$(call conditions,PROGRAM)

microcode:
	$(PYTHON) ucode.py

# $(call programs,DIRECTORY,COUNT,COUNT WITH FAULTS,SEED): the bus error handlers are those of the 68030 with some use of the FPU in front.
define programs
	@mkdir -p $(1)
	$(CROSS)as -m68030 -m68881 -o $(BUILD)/handlers.o handlers.S
	$(CROSS)objcopy -O binary $(BUILD)/handlers.o $(BUILD)/handlers.bin
	$(CROSS)as -m68020 -o $(BUILD)/faults.o $(BENCH)/faults.S
	$(CROSS)objcopy -O binary $(BUILD)/faults.o $(BUILD)/faults.bin
	$(CROSS)as -m68030 -o $(BUILD)/paging.o $(BENCH)/paging.S
	$(CROSS)objcopy -O binary $(BUILD)/paging.o $(BUILD)/paging.bin
	tail -c +769 $(BUILD)/handlers.bin | cat - $(BUILD)/faults.bin > $(1)/faults.bin
	tail -c +769 $(BUILD)/handlers.bin | cat - $(BUILD)/paging.bin > $(1)/paging.bin
	$(PYTHON) gen.py $(1)/random.bin $(1)/random.expected $(BUILD)/handlers.bin --count $(2) --seed $(4)
	$(PYTHON) gen.py $(1)/few.bin $(1)/few.expected $(BUILD)/handlers.bin --count $(3) --seed $(4)
endef

# The next `make random` unpacks the usual programs again.
fresh: $(SIM)
	$(call programs,$(BUILD)/fresh,$(COUNT),$(FEW),$(SEED))
	$(MAKE) random faults IMAGES=$(BUILD)/fresh

images:
	$(call programs,$(BUILD)/new,3000,600,2026)
	$(CROSS)as -m68030 -m68881 -o $(BUILD)/fpu.o fpu.S
	$(CROSS)ld -Ttext 0 -e 0 -o $(BUILD)/fpu.elf $(BUILD)/fpu.o
	$(CROSS)objcopy -O binary $(BUILD)/fpu.elf $(BUILD)/new/fpu.bin
	tar -C $(BUILD)/new --sort=name --owner=0 --group=0 --mtime=@0 -c . | xz -9e > images.tar.xz
