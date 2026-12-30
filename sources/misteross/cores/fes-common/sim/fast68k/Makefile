# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the fast 680x0. Run from anywhere: make -C <this directory> TARGET
#   test     all of the next eight; needs only Verilator, a C++ compiler and Python
#   random   random instructions against QEMU's 68020 (the images of ../m68020)
#   dense    short random programs whose instructions depend on each other; the expected memory is the FES 68020's
#   program  exceptions, traces, interrupts, supervisor instructions, and the caches (program.S)
#   mmu      table searches, protection, PTEST, transparent translation, aliases (mmu.S)
#   paging   the random programs behind translation tables whose pages come and go (paging.S)
#   fpu      directed tests of the FPU: what is left to software, state frames, conditions, access errors (fpu.S)
#   float    random programs with FPU instructions against the 68882's exact model (gen_fpu.py), also with missing pages
#   fpa      the FPU's arithmetic alone against the same model (fpa_vectors.py)
#   fresh    new dense programs, checked against the FES 68020: make fresh SEED=7 (needs pip install unicorn)
#            (fast-paging-amiga.bin is for the A4000's processor card, in fes-amiga)
#   fresh-float, fresh-fpa   new ones of those: make fresh-float SEED=7 (needs pip install mpmath)
#   images   builds images.tar.xz again; needs pip install unicorn mpmath and an m68k assembler (CROSS=prefix)
# A run leaves its images, 16 MiB each, in build/images.
VERILATOR ?= verilator
RTL := ../../rtl/fast68k
OLDER := ../m68020
BUILD ?= build
JOBS ?= $(shell nproc)
CROSS ?= m68k-linux-gnu-
PYTHON ?= python3
SEED ?= 1
COUNT ?= 2000
SRCS := $(addprefix $(RTL)/, fast68k_pkg.sv fast68k_ram.sv fast68k_fpa.sv fast68k_fpu.sv fast68k_front.sv fast68k_decode.sv fast68k_alu.sv \
	fast68k_slow.sv fast68k_mem.sv fast68k_seq.sv fast68k.sv)
SIM := $(BUILD)/sim/Vfast68k
OLDSIM := $(abspath $(BUILD))/m68020/sim/Vm68020
IMAGES := $(BUILD)/images

.PHONY: test random dense program mmu paging fpu float fpa fresh fresh-float fresh-fpa images FORCE
test: random dense program mmu paging fpu float fpa

# Registers without a reset start with random values.  A loop of logic is an error.
$(SIM): $(SRCS) bench.cpp
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal -Wno-lint -Wno-style -Werror-UNOPTFLAT \
		--public-flat-rw --top-module fast68k -CFLAGS "-O2 -std=c++17" --Mdir $(BUILD)/sim $(SRCS) $(abspath bench.cpp) \
		> $(BUILD)/sim.log || { tail -40 $(BUILD)/sim.log; exit 1; }

$(OLDSIM):
	$(MAKE) -C $(OLDER) BUILD=$(abspath $(BUILD))/m68020 $(OLDSIM)

$(IMAGES)/dense.bin: images.tar.xz $(OLDER)/images.tar.xz
	@mkdir -p $(IMAGES)
	$(PYTHON) -m tarfile -e $(OLDER)/images.tar.xz $(IMAGES)
	$(PYTHON) -m tarfile -e images.tar.xz $(IMAGES)
	@touch $@

# Each line: CACR and the conditions.
define PLAIN
0 --seed 1
0x80008000 --lat 6 --seed 2
0x80008000 --waits --irq --seed 3
0x80008000 --waits --irq --nc 10 --seed 4
0x80008000 --resets 400 --seed 5
endef
# Bit 0 of the first word: pages of 8 KiB; bit 1: tables of its own for the supervisor.
define PAGED
0x80008000 --seed 5
0x80008001 --waits --irq --seed 6
0x80008002 --nc 5 --seed 7
0x80008003 --waits --irq --seed 8
endef
# Interrupts write to pages of the program: the supervisor needs its own tables then.
define PAGED_FPU
0x80008001 --waits --seed 6
0x80008003 --waits --irq --nc 5 --seed 8
endef
export PLAIN PAGED PAGED_FPU

# $(call runs,LIST,IMAGE,PAGING,COMPARE)
define runs
	@echo "$$$(1)" | nl -w1 | xargs -P $(JOBS) -L 1 sh -c 't=$(2).$(1).$$0; c=$$1; shift; \
		$(PYTHON) start.py $(2).bin $$t.bin $$c $(3) || exit 255; \
		$(SIM) $$t.bin $$t.out --cacr $$c $(if $(3),--swap $$((c % 2 + 1))) --max 60000000 "$$@" > $$t.log || { echo "$$t $$*"; cat $$t.log; exit 255; }; \
		$(PYTHON) $(or $(4),$(OLDER)/compare.py) $$t.out $(2).expected || { echo "$$t $$*"; exit 255; }'
endef

random: $(SIM) $(IMAGES)/dense.bin
	$(call runs,PLAIN,$(IMAGES)/random)

dense: $(SIM) $(IMAGES)/dense.bin
	$(call runs,PLAIN,$(IMAGES)/dense)

paging: $(SIM) $(IMAGES)/dense.bin
	$(call runs,PAGED,$(IMAGES)/random,$(IMAGES)/fast-paging.bin)
	$(call runs,PAGED,$(IMAGES)/dense,$(IMAGES)/fast-paging.bin)

program mmu fpu: $(SIM) $(IMAGES)/dense.bin
	@printf '%s\n' 0 0x80008000 | xargs -P $(JOBS) -L 1 sh -c '$(SIM) $(IMAGES)/fast-$@.bin --max 900000 --cacr $$0 || exit 255'

FPU := ../m68882
float: $(SIM) $(IMAGES)/dense.bin
	$(call runs,PLAIN,$(IMAGES)/float,,$(FPU)/compare.py)
	$(call runs,PAGED_FPU,$(IMAGES)/float,$(IMAGES)/fast-paging.bin,$(FPU)/compare.py)

$(BUILD)/fpa/Vfpa_top: $(addprefix $(RTL)/, fast68k_pkg.sv fast68k_fpa.sv) fpa_top.sv fpa_tb.cpp
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign unique --x-initial unique --no-timing -Wno-fatal -Wno-lint -Wno-style -Werror-UNOPTFLAT \
		--top-module fpa_top -CFLAGS "-O2 -std=c++17" --Mdir $(BUILD)/fpa $(RTL)/fast68k_pkg.sv $(RTL)/fast68k_fpa.sv fpa_top.sv $(abspath fpa_tb.cpp) \
		> $(BUILD)/fpa.log || { tail -40 $(BUILD)/fpa.log; exit 1; }
fpa: $(BUILD)/fpa/Vfpa_top $(IMAGES)/dense.bin
	$< $(IMAGES)/fpa.txt
	$< $(IMAGES)/fpa.txt --gaps

$(BUILD)/fresh-float.bin: FORCE
	@mkdir -p $(BUILD)
	$(CROSS)as -m68040 fpu_handlers.S -o $(BUILD)/fpu_handlers.o
	$(CROSS)objcopy -O binary $(BUILD)/fpu_handlers.o $(BUILD)/fpu_handlers.bin
	$(PYTHON) gen_fpu.py $@ $(BUILD)/fresh-float.expected $(BUILD)/fpu_handlers.bin --count $(COUNT) --seed $(SEED)
fresh-float: $(SIM) $(BUILD)/fresh-float.bin $(IMAGES)/dense.bin
	$(call runs,PLAIN,$(BUILD)/fresh-float,,$(FPU)/compare.py)
	$(call runs,PAGED_FPU,$(BUILD)/fresh-float,$(IMAGES)/fast-paging.bin,$(FPU)/compare.py)

$(BUILD)/fresh-fpa.txt: FORCE
	@mkdir -p $(BUILD)
	$(PYTHON) fpa_vectors.py $@ $(COUNT)0 $(SEED)
fresh-fpa: $(BUILD)/fpa/Vfpa_top $(BUILD)/fresh-fpa.txt
	$^
	$^ --gaps

# Unicorn has a few flags wrong where X and C differ, so the FES 68020 has the last word.
$(BUILD)/fresh.bin: $(OLDSIM) FORCE
	$(PYTHON) gen_dense.py $@ $(BUILD)/fresh.expected --count $(COUNT) --seed $(SEED)
	$(OLDSIM) $@ $(BUILD)/fresh.out --max 90000000 > $(BUILD)/fresh.log || { cat $(BUILD)/fresh.log; exit 1; }
	mv $(BUILD)/fresh.out $(BUILD)/fresh.expected
FORCE:

fresh: $(SIM) $(BUILD)/fresh.bin
	$(call runs,PLAIN,$(BUILD)/fresh)

images: $(BUILD)/fresh.bin $(BUILD)/fresh-float.bin $(BUILD)/fresh-fpa.txt
	@mkdir -p $(BUILD)/new
	for i in bin expected expected.list expected.writers; do cp $(BUILD)/fresh.$$i $(BUILD)/new/dense.$$i || exit 1; done
	$(CROSS)as -m68040 program.S -o $(BUILD)/program.o
	$(CROSS)ld -Ttext 0 -Tbss 0x20000 -e 0 $(BUILD)/program.o -o $(BUILD)/program.elf
	$(CROSS)objcopy -O binary $(BUILD)/program.elf $(BUILD)/new/fast-program.bin
	$(CROSS)as -m68040 mmu.S -o $(BUILD)/mmu.o
	$(CROSS)ld -Ttext 0 -Tbss 0x10000 -e 0 $(BUILD)/mmu.o -o $(BUILD)/mmu.elf
	$(CROSS)objcopy -O binary $(BUILD)/mmu.elf $(BUILD)/new/fast-mmu.bin
	$(CROSS)as -m68040 paging.S -o $(BUILD)/paging.o
	$(CROSS)ld -Ttext 0x6300 -e 0 $(BUILD)/paging.o -o $(BUILD)/paging.elf
	$(CROSS)objcopy -O binary $(BUILD)/paging.elf $(BUILD)/new/fast-paging.bin
	$(CROSS)as -m68040 --defsym HIGH=0x07000000 paging.S -o $(BUILD)/paging_amiga.o
	$(CROSS)ld -Ttext 0x6300 -e 0 $(BUILD)/paging_amiga.o -o $(BUILD)/paging_amiga.elf
	$(CROSS)objcopy -O binary $(BUILD)/paging_amiga.elf $(BUILD)/new/fast-paging-amiga.bin
	$(CROSS)as -m68040 fpu.S -o $(BUILD)/fpu.o
	$(CROSS)ld -Ttext 0 -Tbss 0x10000 -e 0 $(BUILD)/fpu.o -o $(BUILD)/fpu.elf
	$(CROSS)objcopy -O binary $(BUILD)/fpu.elf $(BUILD)/new/fast-fpu.bin
	for i in bin expected; do cp $(BUILD)/fresh-float.$$i $(BUILD)/new/float.$$i || exit 1; done
	cp $(BUILD)/fresh-fpa.txt $(BUILD)/new/fpa.txt
	tar -C $(BUILD)/new --sort=name --owner=0 --group=0 --mtime=@0 -c . | xz -9e > images.tar.xz
