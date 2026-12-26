# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the FES 68000. Run from anywhere: make -C <this directory> TARGET
#   test       all of the next five; needs only Verilator, a C++ compiler and Python
#   lint       Verilator lint
#   sst        single instructions against SingleStepTests: a sample, or the full
#              set with SST=<checkout of SingleStepTests/m68000>/v1
#   corner     single instructions with operands that are missing there (corner.py)
#   pins       bus protocol, interrupts, exceptions and the opcode map
#   prog       a compiled program under random waits, interrupts and DMA
#   prog-hex   builds prog/torture.hex again, needs an m68k gcc (CROSS=prefix)
VERILATOR ?= verilator
RTL := ../../rtl/m68000
BUILD ?= build
SRCS := $(addprefix $(RTL)/, m68000_pkg.sv m68000_ucode.sv m68000_decode.sv m68000_alu.sv \
	m68000_muldiv.sv m68000_bus.sv m68000.sv)
VFLAGS := -Wall -Wno-DECLFILENAME -Wno-UNUSEDSIGNAL -Wno-UNUSEDPARAM --top-module m68000
SST ?= vendor/singlesteptests
JOBS ?= $(shell nproc)
CROSS ?= m68k-linux-gnu-
PYTHON ?= python3

.PHONY: test lint sst corner pins prog prog-hex clean
test: lint sst corner pins prog

lint:
	$(VERILATOR) --lint-only $(VFLAGS) $(SRCS)
	$(VERILATOR) --lint-only $(VFLAGS) -GADDR_REG=1 $(SRCS)
	$(VERILATOR) --lint-only $(VFLAGS) -GSTEP_RAM=1 $(SRCS)

$(BUILD)/steps.h: $(RTL)/m68000_pkg.sv
	@mkdir -p $(BUILD)
	grep -o 'U_[A-Z0-9]*=[0-9]*' $< | sed 's/\(.*\)=\(.*\)/static const int \1 = \2;/' > $@

$(BUILD)/sst/Vm68000: $(SRCS) sst_main.cpp $(BUILD)/steps.h
	$(VERILATOR) --cc --exe --build -j $(JOBS) -O3 --x-assign fast --x-initial fast $(VFLAGS) --public-flat-rw \
		-CFLAGS "-O2 -std=c++17 -I$(abspath $(BUILD))" --Mdir $(BUILD)/sst $(SRCS) $(abspath sst_main.cpp) > $(BUILD)/sst.log || { tail -40 $(BUILD)/sst.log; exit 1; }

# $(call vectors,DIRECTORY,NAME) runs every vector file in a directory. A runner
# that stops early fails the target even when the other files all pass.
define vectors
	@run=ok; ls $(1)/*.json.bin | xargs -P $(JOBS) -n 4 $(BUILD)/sst/Vm68000 -v 0 > $(BUILD)/$(2).out || run=failed; \
	grep -v '^total' $(BUILD)/$(2).out | sort > $(BUILD)/$(2).txt; \
	awk '{p+=$$2; n+=$$4; if ($$2!=$$4) {bad++; print}} END {printf "$(2): %d of %d vectors pass\n", p, n; exit bad!=0 || n==0}' $(BUILD)/$(2).txt && \
	{ [ $$run = ok ] || { echo "$(2): a test runner failed"; exit 1; }; }
endef

sst: $(BUILD)/sst/Vm68000
	$(call vectors,$(SST),sst)

corner: $(BUILD)/sst/Vm68000
	$(PYTHON) corner.py $(BUILD)/corner
	$(call vectors,$(BUILD)/corner,corner)

# Registers without a reset start with random values in the next two.
PINFLAGS := -O3 --x-assign unique --x-initial unique $(VFLAGS) -CFLAGS "-O2 -std=c++17 -I$(CURDIR)"

# The models in *-ar have ADDR_REG = 1 and at least two clks between enables.
ARFLAGS := -GADDR_REG=1 -CFLAGS -DMIN_GAP=2
$(BUILD)/pins-ar/Vm68000 $(BUILD)/prog-ar/Vm68000: PINFLAGS += $(ARFLAGS)
# The model in *-sr has STEP_RAM = 1.
$(BUILD)/pins-sr/Vm68000: PINFLAGS += -GSTEP_RAM=1 -CFLAGS -DSTEP_RAM

$(BUILD)/pins/Vm68000 $(BUILD)/pins-ar/Vm68000 $(BUILD)/pins-sr/Vm68000: $(SRCS) pins_main.cpp rig.h opcodes.h
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) $(PINFLAGS) --Mdir $(@D) $(SRCS) $(abspath pins_main.cpp) \
		> $(@D).log || { tail -40 $(@D).log; exit 1; }

pins: $(BUILD)/pins/Vm68000 $(BUILD)/pins-ar/Vm68000 $(BUILD)/pins-sr/Vm68000
	@printf '%s\n' '-g 0' '-g 1' '-g -5' '-o 0/3' '-o 1/3' '-o 2/3' | xargs -P $(JOBS) -L 1 $<
	@printf '%s\n' '-g 0' '-g 1' '-g -5' '-o 0/3' '-o 1/3' '-o 2/3' | xargs -P $(JOBS) -L 1 $(word 2,$^)
	@printf '%s\n' '-g 0' '-g 1' '-g -5' | xargs -P $(JOBS) -L 1 $(word 3,$^)

$(BUILD)/prog/Vm68000 $(BUILD)/prog-ar/Vm68000: $(SRCS) prog_main.cpp rig.h prog/torture.c
	@mkdir -p $(BUILD)
	$(VERILATOR) --cc --exe --build -j $(JOBS) $(PINFLAGS) --Mdir $(@D) $(SRCS) $(abspath prog_main.cpp) \
		> $(@D).log || { tail -40 $(@D).log; exit 1; }

# see prog_main.cpp for the letters
prog: $(BUILD)/prog/Vm68000 $(BUILD)/prog-ar/Vm68000
	@printf '%s\n' - w wvi1 di wd5 hr wvidrh4 | xargs -P $(JOBS) -I '{}' $< prog/torture.hex '{}'
	@printf '%s\n' - wvidrh4 | xargs -P $(JOBS) -I '{}' $(word 2,$^) prog/torture.hex '{}'

prog-hex:
	@mkdir -p $(BUILD)
	$(CROSS)gcc -m68000 -O2 -fomit-frame-pointer -ffreestanding -fno-builtin -fno-pic -no-pie -nostdlib -Wall \
		-Wl,-T,prog/link.ld -Wl,--build-id=none -Wl,--no-warn-rwx-segments -Wl,-z,noexecstack \
		-o $(BUILD)/torture.elf prog/start.S prog/torture.c
	$(CROSS)objcopy -O binary $(BUILD)/torture.elf $(BUILD)/torture.bin
	sh prog/tohex.sh $(BUILD)/torture.bin "start.S and torture.c, built by make prog-hex with gcc $(shell $(CROSS)gcc -dumpfullversion)" > prog/torture.hex

clean:
	rm -rf $(BUILD)
