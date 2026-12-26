# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the FES 68EC020. Run from anywhere: make -C <this directory> TARGET
#   test       all of the next five; needs only Verilator, a C++ compiler and Python
#   lint       Verilator lint
#   random     random instructions against QEMU's 68020, under waits, port sizes, interrupts and DMA
#   faults     the random instructions again, with bus errors on random cycles (faults.S)
#   program    exceptions, stacks, traces, bus errors and the cache (program.S)
#   timing     clock counts against the tables of Motorola's manual (timing.py)
#   fresh      new random instructions: make fresh SEED=7 COUNT=9000 (needs pip install unicorn)
#   lockstep   an older version beside this one on random programs, every clock compared:
#              make lockstep OLD=<its rtl/m68020> [SEEDS=16] [CLOCKS=2000000] [FAULTS=0]
#              (FAULTS=0 leaves out bus errors, address errors and long frames)
#   images     builds images.tar.xz again; also needs an m68k assembler (CROSS=prefix)
VERILATOR ?= verilator
RTL := ../../rtl/m68020
BUILD ?= build
JOBS ?= $(shell nproc)
CROSS ?= m68k-linux-gnu-
PYTHON ?= python3
SEED ?= 1
COUNT ?= 9000
SEEDS ?= 16
CLOCKS ?= 2000000
FAULTS ?= 1
SRCS := $(addprefix $(RTL)/, m68020_pkg.sv m68020_decode.sv m68020_alu.sv m68020_muldiv.sv m68020_bus.sv \
	m68020_fetch.sv m68020.sv)
WARNINGS := -Wall -Wno-DECLFILENAME -Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM -Wno-PINCONNECTEMPTY
SIM := $(BUILD)/sim/Vm68020
IMAGES := $(BUILD)/images

.PHONY: test lint random faults program timing fresh lockstep images
test: lint random faults program timing

lint:
	$(VERILATOR) --lint-only $(WARNINGS) --top-module m68020 $(SRCS)

# Registers without a reset start with random values.
$(SIM): $(SRCS) image_main.cpp
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal \
		-Wno-lint -Wno-style --top-module m68020 -CFLAGS "-std=c++17" -MAKEFLAGS "OPT_FAST=-O2" \
		--Mdir $(BUILD)/sim $(SRCS) $(abspath image_main.cpp) > $(BUILD)/sim.log || { tail -40 $(BUILD)/sim.log; exit 1; }

$(IMAGES)/random.bin: images.tar.xz
	@mkdir -p $(IMAGES)
	$(PYTHON) -m tarfile -e $< $(IMAGES)
	@touch $@

# $(call vectors,NAME) runs an image under four sets of conditions
define vectors
	@printf '%s\n' '1' '2 --waits --irq --dma' '3 --ports' '4 --slow-enable --ports --waits --irq --dma' \
		| xargs -P $(JOBS) -L 1 sh -c '$(SIM) $(1).bin $(1).out$$0 --seed $$0 "$$@" > $(1).log$$0 || { cat $(1).log$$0; exit 1; }; \
			$(PYTHON) compare.py $(1).out$$0 $(1).expected'
endef

random: $(SIM) $(IMAGES)/random.bin
	$(call vectors,$(IMAGES)/random)

# The handler repairs an access or does it itself. The results must be those without bus errors.
faults: $(SIM) $(IMAGES)/random.bin
	@printf '%s\n' '11' '12 --waits --irq --dma' '13 --ports --waits' '14 --slow-enable --ports --waits --irq --dma' \
		| xargs -P $(JOBS) -L 1 sh -c '$(SIM) $(IMAGES)/random.bin $(IMAGES)/faults.out$$0 --faults $(IMAGES)/faults.bin \
			--max 60000000 --seed $$0 "$$@" > $(IMAGES)/faults.log$$0 || { cat $(IMAGES)/faults.log$$0; exit 1; }; \
			tail -n 1 $(IMAGES)/faults.log$$0; $(PYTHON) compare.py $(IMAGES)/faults.out$$0 $(IMAGES)/random.expected'

program: $(SIM) $(IMAGES)/random.bin
	@printf '%s\n' '--seed 1' '--waits --ports --seed 2' '--slow-enable --waits --seed 3' '--ports --waits --dma --seed 9' \
		| xargs -P $(JOBS) -L 1 $(SIM) $(IMAGES)/program.bin --max 1000000

timing: $(SIM) $(IMAGES)/random.bin
	$(PYTHON) timing.py $(IMAGES)/timing.bin --sim $(SIM)

fresh: $(SIM)
	$(PYTHON) gen.py $(BUILD)/fresh.bin $(BUILD)/fresh.expected --count $(COUNT) --seed $(SEED)
	$(call vectors,$(BUILD)/fresh)

lockstep:
	@test -f "$(OLD)/m68020.sv" || { echo "make lockstep OLD=<an older rtl/m68020>"; exit 1; }
	@mkdir -p $(BUILD)/old
	@for f in $(notdir $(SRCS)); do \
		sed 's/m68020/ref68k/g' "$(OLD)/$$f" > $(BUILD)/old/$$(echo $$f | sed 's/m68020/ref68k/'); done
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal \
		-Wno-lint -Wno-style -Wno-MULTIDRIVEN --top-module lockstep -CFLAGS "-std=c++17" -MAKEFLAGS "OPT_FAST=-O2" \
		--Mdir $(BUILD)/lockstep $(patsubst $(RTL)/m68020%, $(BUILD)/old/ref68k%, $(SRCS)) $(SRCS) lockstep.sv \
		$(abspath lockstep_main.cpp) > $(BUILD)/lockstep.log || { tail -40 $(BUILD)/lockstep.log; exit 1; }
	@for i in $$(seq $(SEEDS)); do echo "$$i $(CLOCKS) $$(( i % 4 - 1 )) $(FAULTS)"; done \
		| xargs -P $(JOBS) -L 1 $(BUILD)/lockstep/Vlockstep

images:
	@mkdir -p $(BUILD)/new
	$(PYTHON) gen.py $(BUILD)/new/random.bin $(BUILD)/new/random.expected --count 3000 --seed 2020
	$(CROSS)as -m68020 -o $(BUILD)/program.o program.S
	$(CROSS)ld -Ttext 0 -Tbss 0x400000 -e 0 -o $(BUILD)/program.elf $(BUILD)/program.o
	$(CROSS)objcopy -O binary $(BUILD)/program.elf $(BUILD)/new/program.bin
	$(CROSS)as -m68020 -o $(BUILD)/faults.o faults.S
	$(CROSS)objcopy -O binary $(BUILD)/faults.o $(BUILD)/new/faults.bin
	$(PYTHON) timing.py $(BUILD)/new/timing.bin --build --cross $(CROSS)
	tar -C $(BUILD)/new --sort=name --owner=0 --group=0 --mtime=@0 -c . | xz -9e > images.tar.xz
