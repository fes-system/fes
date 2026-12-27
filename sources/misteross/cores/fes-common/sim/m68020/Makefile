# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the FES 68EC020 and 68EC030. Run from anywhere: make -C <this directory> TARGET
#   test       all of the next eight; needs only Verilator, a C++ compiler and Python
#   lint       Verilator lint
#   random     random instructions against QEMU's 68020, under waits, port sizes, interrupts and DMA
#   faults     the random instructions again, with bus errors on random cycles (faults.S)
#   program    exceptions, stacks, traces, bus errors and the cache (program.S)
#   timing     clock counts of both against the tables of Motorola's manuals (timing.py)
#   m68030     the 68EC030 with its caches on: random, faults and program again, now with synchronous
#              cycles, bursts and uncached memory, and the rules of the
#              data cache and the access control registers (cache.S)
#   mmu        the 68030 behind translation tables: random programs with page faults (paging.S,
#              mmu_model.h), and the rules of the MMU (mmu.S)
#   copro      the 68020 and the 68030 with the coprocessor interface: random dialogues with a coprocessor
#              (gen_cp.py), and its exceptions, frames, save and restore (copro.S)
#   fresh      new random instructions: make fresh SEED=7 COUNT=9000 (needs pip install unicorn);
#              fresh-copro does it for the coprocessor and needs nothing more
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
	m68030_bus.sv m68030_mmu.sv m68030_ram.sv m68030_clocks.sv m68020_fetch.sv m680x0.sv)
WARNINGS := -Wall -Wno-DECLFILENAME -Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM -Wno-PINCONNECTEMPTY
SIM := $(BUILD)/sim/Vm68020
SIM030 := $(BUILD)/sim030/Vm68ec030
SIMMMU := $(BUILD)/simmmu/Vm68030
SIMCP := $(BUILD)/simcp/Vm68020
SIMCPMMU := $(BUILD)/simcpmmu/Vm68030
IMAGES := $(BUILD)/images

.PHONY: test lint random faults program timing m68030 mmu copro fresh fresh-copro lockstep images
test: lint random faults program timing m68030 mmu copro

lint:
	$(VERILATOR) --lint-only $(WARNINGS) --top-module m68020 $(SRCS) $(RTL)/m68020.sv
	$(VERILATOR) --lint-only $(WARNINGS) --top-module m68ec030 $(SRCS) $(RTL)/m68ec030.sv
	$(VERILATOR) --lint-only $(WARNINGS) --top-module m68030 $(SRCS) $(RTL)/m68030.sv
	$(VERILATOR) --lint-only $(WARNINGS) -GCOPROCESSOR=1 --top-module m68020 $(SRCS) $(RTL)/m68020.sv
	$(VERILATOR) --lint-only $(WARNINGS) -GCOPROCESSOR=1 --top-module m68ec030 $(SRCS) $(RTL)/m68ec030.sv
	$(VERILATOR) --lint-only $(WARNINGS) -GCOPROCESSOR=1 --top-module m68030 $(SRCS) $(RTL)/m68030.sv

# Registers without a reset start with random values.
# $(call simulation,TOP,DIRECTORY,FLAGS,PARAMETERS)
define simulation
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal \
		-Wno-lint -Wno-style $(4) --top-module $(1) -CFLAGS '-std=c++17 -DCPU=V$(1) -DCPU_HEADER=\"V$(1).h\" $(3)' -MAKEFLAGS "OPT_FAST=-O2" \
		--Mdir $(BUILD)/$(2) $(SRCS) $(RTL)/$(1).sv $(abspath image_main.cpp) > $(BUILD)/$(2).log || { tail -40 $(BUILD)/$(2).log; exit 1; }
endef

$(SIM): $(SRCS) $(RTL)/m68020.sv image_main.cpp
	$(call simulation,m68020,sim)

$(SIM030): $(SRCS) $(RTL)/m68ec030.sv image_main.cpp
	$(call simulation,m68ec030,sim030,-DM68030)

$(SIMMMU): $(SRCS) $(RTL)/m68030.sv image_main.cpp mmu_model.h
	$(call simulation,m68030,simmmu,-DM68030 -DMMU)

$(SIMCP): $(SRCS) $(RTL)/m68020.sv image_main.cpp
	$(call simulation,m68020,simcp,,-GCOPROCESSOR=1)

$(SIMCPMMU): $(SRCS) $(RTL)/m68030.sv image_main.cpp mmu_model.h
	$(call simulation,m68030,simcpmmu,-DM68030 -DMMU,-GCOPROCESSOR=1)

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

timing: $(SIM) $(SIM030) $(SIMMMU) $(IMAGES)/random.bin
	$(PYTHON) timing.py $(IMAGES)/timing.bin --sim $(SIM)
	$(PYTHON) timing.py $(IMAGES)/timing.bin --cpu 030 --sim $(SIM030)
	$(PYTHON) timing.py $(IMAGES)/timing.bin --cpu 030 --sim $(SIM030) --wait 1
	$(PYTHON) timing.py $(IMAGES)/timing.bin --cpu 030 --sim $(SIM030) --wait 2
	$(PYTHON) timing.py $(IMAGES)/timing.bin --cpu 030 --sim $(SIMMMU)

# Each line: IMAGE, CACR and the conditions. The memory is compared if the model has worked it out.
define RUNS030
random 0x3111 --sync --burst --seed 1
random 0x3111 --sync --burst --ports --inhibit --seed 2 --ac 0x8610 0x8520
random 0x2101 --sync --waits --irq --dma --seed 3
random 0x3313 --ac 0x8450 0x8514 --sync --burst --inhibit --slow-enable --ports --waits --irq --dma --seed 4
random 0x3111 --sync --burst --faults $(IMAGES)/faults.bin --waits --irq --dma --seed 579
random 0x3111 --sync --burst --faults $(IMAGES)/faults.bin --ports --inhibit --waits --irq --dma --seed 6
program 0 --sync --seed 1
program 0 --sync --burst --ports --waits --dma --slow-enable --seed 2
cache 0 --steady --seed 1
cache 0 --steady --waits --seed 2
cache 0 --ports --seed 3
cache 0 --sync --burst --ports --waits --dma --slow-enable --seed 4
endef
export RUNS030

# The random programs get the handler that repairs the tables.
define RUNSMMU
random 0x0001 --seed 2
random 0x3111 --sync --burst --seed 8
random 0x3111 --sync --burst --ports --inhibit --seed 21
random 0x3313 --sync --burst --waits --irq --dma --ports --slow-enable --inhibit --seed 31
random 0x2101 --sync --waits --irq --dma --seed 26
random 0x3111 --sync --burst --waits --irq --seed 10
random 0x3111 --sync --waits --ports --retry --seed 12
mmu 0 --retry --sync --waits --ports --seed 5
mmu 0 --seed 1
mmu 0 --steady --seed 2
mmu 0 --sync --burst --ports --waits --dma --slow-enable --seed 3
endef
export RUNSMMU

# Each line: the processor, IMAGE and the conditions. program and random have no coprocessor on the bus.
define RUNSCP
020 dialogue --seed 1
020 dialogue --waits --irq --dma --seed 2
020 dialogue --slow-enable --ports --waits --irq --dma --seed 3
020 dialogue --faults $(IMAGES)/faults.bin --ports --waits --irq --dma --seed 4
020 random --ports --waits --irq --seed 5
020 program --ports --waits --dma --seed 6
020 copro --seed 1
020 copro --slow-enable --ports --waits --dma --seed 2
030 dialogue --cacr 0x3111 --sync --burst --irq --seed 5
030 dialogue --cacr 0x3313 --sync --burst --inhibit --slow-enable --ports --waits --irq --dma --seed 6
030 dialogue --cacr 0x3111 --sync --burst --faults $(IMAGES)/faults.bin --ports --irq --dma --seed 7
030 dialogue --cacr 0x3111 --sync --burst --ports --waits --irq --dma --retry --mmu $(IMAGES)/paging.bin --seed 8
030 random --cacr 0x3111 --sync --burst --irq --mmu $(IMAGES)/paging.bin --seed 9
030 mmu --cacr 0 --sync --waits --ports --seed 5
030 copro --cacr 0 --seed 3
030 copro --cacr 0x3111 --steady --seed 4
030 copro --cacr 0x3111 --sync --burst --slow-enable --ports --waits --dma --retry --seed 5
endef
export RUNSCP

# $(call conditions,LIST,SIMULATOR,FLAGS FOR THE RANDOM PROGRAMS)
define conditions
	@echo "$$$(1)" | nl -w1 | xargs -P $(JOBS) -L 1 sh -c 'o=$(IMAGES)/$(1).$$0; i=$(IMAGES)/$$1; c=$$2; shift 2; \
		[ ! -f $$i.expected ] || set -- "$$@" $(3); \
		$(2) $$i.bin $$o.out --cacr $$c --max 60000000 "$$@" > $$o.log || { echo "$$i $$*"; cat $$o.log; exit 255; }; \
		if [ -f $$i.expected ]; then $(PYTHON) compare.py $$o.out $$i.expected || exit 255; else tail -n 1 $$o.log; fi'
endef

m68030: $(SIM030) $(IMAGES)/random.bin
	$(call conditions,RUNS030,$(SIM030))

mmu: $(SIMMMU) $(IMAGES)/random.bin
	$(call conditions,RUNSMMU,$(SIMMMU),--mmu $(IMAGES)/paging.bin)

copro: $(SIMCP) $(SIMCPMMU) $(IMAGES)/random.bin
	@echo "$$RUNSCP" | nl -w1 | xargs -P $(JOBS) -L 1 sh -c 'o=$(IMAGES)/RUNSCP.$$0; i=$(IMAGES)/$$2; \
		[ $$1 = 020 ] && s=$(SIMCP) || s=$(SIMCPMMU); shift 2; \
		$$s $$i.bin $$o.out --max 60000000 "$$@" > $$o.log || { echo "$$i $$*"; cat $$o.log; exit 255; }; \
		if [ -f $$i.expected ]; then $(PYTHON) compare.py $$o.out $$i.expected || exit 255; else tail -n 1 $$o.log; fi'

fresh-copro: $(SIMCP) $(SIMCPMMU) $(IMAGES)/random.bin
	$(PYTHON) gen_cp.py $(IMAGES)/dialogue.bin $(IMAGES)/dialogue.expected --count $(COUNT) --seed $(SEED)
	$(MAKE) copro; r=$$?; $(PYTHON) -m tarfile -e images.tar.xz $(IMAGES); exit $$r

fresh: $(SIM)
	$(PYTHON) gen.py $(BUILD)/fresh.bin $(BUILD)/fresh.expected --count $(COUNT) --seed $(SEED)
	$(call vectors,$(BUILD)/fresh)

lockstep:
	@test -f "$(OLD)/m68020.sv" || { echo "make lockstep OLD=<an older rtl/m68020>"; exit 1; }
	@mkdir -p $(BUILD)/old
	@for f in "$(OLD)"/*.sv; do sed 's/m68020/ref68k/g; s/m680x0/ref680x0/g; s/m68030_\(bus\|ram\|mmu\|clocks\)/ref68030_\1/g' "$$f" \
		> $(BUILD)/old/$$(basename $$f | sed 's/m68020/ref68k/; s/m68/ref68/'); done
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal \
		-Wno-lint -Wno-style -Wno-MULTIDRIVEN --top-module lockstep +define+OLD=$(if $(wildcard $(OLD)/m680x0.sv),old.cpu,old) -CFLAGS "-std=c++17" -MAKEFLAGS "OPT_FAST=-O2" \
		--Mdir $(BUILD)/lockstep $(BUILD)/old/ref68k_pkg.sv -y $(BUILD)/old $(SRCS) $(RTL)/m68020.sv lockstep.sv \
		$(abspath lockstep_main.cpp) > $(BUILD)/lockstep.log || { tail -40 $(BUILD)/lockstep.log; exit 1; }
	@for i in $$(seq $(SEEDS)); do echo "$$i $(CLOCKS) $$(( i % 4 - 1 )) $(FAULTS)"; done \
		| xargs -P $(JOBS) -L 1 $(BUILD)/lockstep/Vlockstep

images:
	@mkdir -p $(BUILD)/new
	$(PYTHON) gen.py $(BUILD)/new/random.bin $(BUILD)/new/random.expected --count 3000 --seed 2020
	$(CROSS)as -m68020 -o $(BUILD)/program.o program.S
	$(CROSS)ld -Ttext 0 -Tbss 0x400000 -e 0 -o $(BUILD)/program.elf $(BUILD)/program.o
	$(CROSS)objcopy -O binary $(BUILD)/program.elf $(BUILD)/new/program.bin
	$(CROSS)as -m68020 -o $(BUILD)/cache.o cache.S
	$(CROSS)ld -Ttext 0 -e 0 -o $(BUILD)/cache.elf $(BUILD)/cache.o
	$(CROSS)objcopy -O binary $(BUILD)/cache.elf $(BUILD)/new/cache.bin
	$(CROSS)as -m68020 -o $(BUILD)/faults.o faults.S
	$(CROSS)objcopy -O binary $(BUILD)/faults.o $(BUILD)/new/faults.bin
	$(CROSS)as -m68030 -o $(BUILD)/paging.o paging.S
	$(CROSS)objcopy -O binary $(BUILD)/paging.o $(BUILD)/new/paging.bin
	$(CROSS)as -m68030 -o $(BUILD)/mmu.o mmu.S
	$(CROSS)ld -Ttext 0 -e 0 -o $(BUILD)/mmu.elf $(BUILD)/mmu.o
	$(CROSS)objcopy -O binary $(BUILD)/mmu.elf $(BUILD)/new/mmu.bin
	$(PYTHON) gen_cp.py $(BUILD)/new/dialogue.bin $(BUILD)/new/dialogue.expected --count 1500 --seed 2020
	$(CROSS)as -m68020 -o $(BUILD)/copro.o copro.S
	$(CROSS)ld -Ttext 0 -e 0 -o $(BUILD)/copro.elf $(BUILD)/copro.o
	$(CROSS)objcopy -O binary $(BUILD)/copro.elf $(BUILD)/new/copro.bin
	$(PYTHON) timing.py $(BUILD)/new/timing.bin --build --cross $(CROSS)
	tar -C $(BUILD)/new --sort=name --owner=0 --group=0 --mtime=@0 -c . | xz -9e > images.tar.xz
