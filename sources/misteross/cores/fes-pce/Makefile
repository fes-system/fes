# SPDX-License-Identifier: GPL-2.0-or-later
# The portable targets do not need FES, Quartus, firmware or games.
BUILD ?= .build
OUT := $(abspath $(BUILD))
VERILATOR ?= verilator
YOSYS ?= yosys
JOBS ?= 2
PCE := rtl/pce_cpu.sv rtl/pce_psg.sv rtl/pce_adpcm.sv rtl/pce_cd.sv \
       rtl/pce_vdc.sv rtl/pce_video.sv rtl/pce_console.sv
ADAPTERS := rtl/pce_cart.sv rtl/pce_iso.sv
SHELL_DIR := ../../boards/de25nano/mister_shell
FES_SCRIPTS := ../../scripts

.PHONY: all test lint synth vectors check-fes diagnostic shell-test
all: test

# Keep the builds separate so parallel tests cannot overwrite each other.
$(OUT):
	mkdir -p "$@"
	printf 'owner: %s / PC Engine portable RTL\npurpose: simulation and synthesis output\nwhen: checks complete\n' "$$USER" > "$@/OWNER"

define bench
$(OUT)/$(1)/V$(2): $(3) sim/$(1)_test.cpp Makefile | $(OUT)
	mkdir -p "$$(@D)"
	cp "$(OUT)/OWNER" "$$(@D)/OWNER"
	$$(VERILATOR) --cc --exe --build -j $$(JOBS) --Mdir "$$(@D)" --top-module $(2) \
	    $(4) $(3) "$$(CURDIR)/sim/$(1)_test.cpp"
endef

$(eval $(call bench,cpu,pce_cpu,rtl/pce_cpu.sv,-Wall))
$(eval $(call bench,video,pce_video,rtl/pce_vdc.sv rtl/pce_video.sv,-Wall))
$(OUT)/staggered/Vpce_video: rtl/pce_vdc.sv rtl/pce_video.sv sim/video_test.cpp Makefile | $(OUT)
	mkdir -p "$(@D)"
	cp "$(OUT)/OWNER" "$(@D)/OWNER"
	$(VERILATOR) -Wall --cc --exe --build -j $(JOBS) --Mdir "$(@D)" --top-module pce_video \
	    -GSINGLE_READ_VRAM="1'b1" -CFLAGS -DPCE_SINGLE_READ_VRAM rtl/pce_vdc.sv rtl/pce_video.sv "$(CURDIR)/sim/video_test.cpp"
$(eval $(call bench,cd,pce_cd,rtl/pce_adpcm.sv rtl/pce_cd.sv,-Wall))
$(eval $(call bench,psg,pce_psg,rtl/pce_psg.sv,-Wall))
$(eval $(call bench,cart,pce_cart,rtl/pce_cart.sv,-Wall))
$(eval $(call bench,iso,pce_iso,rtl/pce_iso.sv,-Wall))
$(eval $(call bench,console,pce_console,$(PCE),-Wall))
$(eval $(call bench,shell,shell_top,sim/shell.vlt sim/shell_top.sv PCE.sv $(PCE) $(ADAPTERS) $(SHELL_DIR)/sys/hps_io.sv,-Wno-PINMISSING -I$(SHELL_DIR)))
$(OUT)/console/Vpce_console $(OUT)/shell/Vshell_top: sim/disc_program.h
$(OUT)/shell/Vshell_top: $(SHELL_DIR)/sys/emu_ports.vh

lint:
	$(VERILATOR) --lint-only -Wall --top-module pce_console $(PCE)
	$(VERILATOR) --lint-only -Wall --top-module pce_cart rtl/pce_cart.sv
	$(VERILATOR) --lint-only -Wall --top-module pce_iso rtl/pce_iso.sv

test: lint $(OUT)/staggered/Vpce_video $(foreach t,cpu video cd psg iso cart console,$(OUT)/$(t)/Vpce_$(t))
	@set -e; for bench in $(filter-out lint,$^); do "$$bench"; done

vectors: rtl/pce_cpu.sv sim/cpu_test.cpp | $(OUT)
	test -n "$(VECTORS)"
	mkdir -p "$(OUT)/vectors"
	cp "$(OUT)/OWNER" "$(OUT)/vectors/OWNER"
	$(VERILATOR) -Wall --cc --exe --build -j $(JOBS) --top-module pce_cpu \
	    --public-flat-rw -CFLAGS -DPCE_VECTORS --Mdir "$(OUT)/vectors" \
	    rtl/pce_cpu.sv "$(CURDIR)/sim/cpu_test.cpp"
	"$(OUT)/vectors/Vpce_cpu" "$(VECTORS)"

# Preserve inferred memories for the target FPGA's block RAM mapper.
synth: | $(OUT)
	$(YOSYS) -l "$(OUT)/synth.log" -p 'read_verilog -sv $(PCE); synth -top pce_console -run begin:fine; techmap; opt; abc -lut 6; clean; check -assert; stat; write_json "$(OUT)/pce_console.json"'

check-fes:
	python3 -B $(FES_SCRIPTS)/port_licenses.py check --tree . --project PCE
	python3 -B $(SHELL_DIR)/build.py check --port .
	python3 -B $(SHELL_DIR)/build.py plan --port .

$(OUT)/backup.pce: $(FES_SCRIPTS)/mister_pce_diagnostic.py ../../diagnostics/mister-pce/hucard.s ../../diagnostics/mister-pce/hucard.cfg | $(OUT)
	python3 -B $< --backup "$@"

diagnostic: $(OUT)/console/Vpce_console $(OUT)/backup.pce
	"$<" "$(OUT)/backup.pce"

shell-test: $(OUT)/shell/Vshell_top $(OUT)/backup.pce check-fes
	"$<" "$(OUT)/backup.pce"
