VERILATOR ?= verilator
PYTHON ?= python3
VERILATOR_WAIVERS = $(shell $(PYTHON) ../../../../scripts/verilator_waivers.py "$(VERILATOR)") ../../../../sim/dreamcast.vlt
QUARTUS_ROOTDIR ?= /data/altera_pro/26.3/quartus
BUILD_DIR ?= ../../../../../../out/sh4
BUILD := $(abspath $(BUILD_DIR))
BIOS_CYCLES ?= 82000000
TOP := fes_sh4_bram_system
BIOS_HOLLY ?= 0
BIOS_RTC_POWER_ON_SECONDS ?= 0
BIOS_BOARD_GDROM ?= 0
BIOS_NATIVE_AICA ?= 0
BIOS_AICA_SDRAM ?= 0
BIOS_BOARD_LOADER ?= $(BIOS_BOARD_GDROM)
BIOS_MENU_CONTROLLER ?= 0
# 1 builds the BIOS models with the SCI and SCIF register stubs.
BIOS_STUB_SERIAL ?= 0
TEST_ONE_HOT_STAGE ?= 0
# NO_USER_BREAK=1 tests the build that keeps the user break registers and never breaks.
NO_USER_BREAK ?= 0
USER_BREAK_DEFINE := $(if $(filter 1,$(NO_USER_BREAK)),-DFES_DC_NO_USER_BREAK)
SIM_DIR := sim$(if $(filter 1,$(NO_USER_BREAK)),-no-user-break)
LPDDR4_BOARD := ../../../../boards/de25nano/dreamcast
LPDDR4_TOP := fes_de25_dreamcast_system
RUNTIME_SRC := $(abspath ../../../../../libmister-runtime/src)
HOLLY_RTL := ../holly/narrow_vote_pipe.sv $(addprefix ../holly/fes_holly_,tile.sv fog.sv mip_affine.sv triangle.sv opaque.sv texture.sv plod_setup.sv plod_qfifo.sv texture_cache.sv coords.sv bin.sv page_epoch_table.sv batch_epoch_watch.sv vertex_batch_payload.sv region.sv region_line.sv ta.sv frame.sv framebuffer.sv)
RTL := fes_sh4_icache.sv fes_sh4_dcache.sv fes_sh4_mmu.sv fes_sh4_integer.sv fes_sh4_multiplier.sv fes_sh4_fpu_regs.sv fes_dreamcast_wram_local.sv fes_sh4_fp_arithmetic.sv fes_sh4_fp_dot.sv fes_sh4_fsca.sv fes_sh7091_ubc.sv fes_sh4.sv fes_sh7091_bsc.sv fes_sh7091_gpio.sv fes_sh7091_cpg.sv fes_sh7091_tmu.sv fes_sh7091_intc.sv fes_sh7091_wdt.sv fes_sh7091_rtc.sv fes_sh7091_serial_async.sv fes_sh7091_sci.sv fes_sh7091_scif.sv fes_sh7091_dmac.sv fes_sh7091_bus.sv fes_sh7091.sv fes_dreamcast_c2dma.sv fes_dreamcast_root_bus.sv fes_dreamcast_sort_dma.sv fes_dreamcast_maple.sv fes_dreamcast_g1.sv fes_dreamcast_g2.sv fes_dreamcast_peripheral_bus.sv fes_aica_rtc.sv fes_dreamcast_pvr_dma.sv fes_dreamcast_pvr_config.sv fes_dreamcast_pvr_display.sv fes_dreamcast_sq_stage.sv $(TOP).sv
PROJECT := $(TOP).qpf $(TOP).qsf $(TOP).sdc fes_sh4_fsca.hex
QUARTUS_JOBS := $(abspath ../../../../scripts/quartus_jobs.py)

# fes_holly_opaque consumes the additional City sampler ports. The stock
# sampler remains a standalone stream test. Keep simulation assets next
# to the executable so $readmemh uses the exact generated lookup tables.
BIOS_CITY := ../../../../sim/dreamcast-replay.vlt $(filter-out ../holly/fes_holly_texture.sv,$(HOLLY_RTL)) \
	-DFES_DE25_HOLLY_STREAM_RECIPROCAL=1 -DFES_DE25_HOLLY_GOURAUD_RECIPROCAL=1 \
	../holly/sim/fp32_atoms.sv "$(abspath ../holly/sim/fp32_atoms.cpp)"

.PHONY: test fit fit-holly fit-holly-hybrid hybrid-holly-cosim hybrid-coh-cosim vram-window-tb bios-model bios-lpddr4-model bios bios-gdrom-test pvr-display-test sq-stage-test serial-stub-test g1-test
bios-model:
	mkdir -p "$(BUILD)/bios"
	cp fes_sh4_fsca.hex "$(BUILD)/bios"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(BUILD)/bios"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall $(USER_BREAK_DEFINE) $(if $(filter 1,$(BIOS_STUB_SERIAL)),-DFES_DC_STUB_SERIAL) --top-module $(TOP) "-GEXTERNAL_MEMORY=1'b1" "-GINTERNAL_HOLLY=1'b$(BIOS_HOLLY)" \
		-CFLAGS "-std=c++20 -ffp-contract=off -DFES_BIOS_INTERNAL_HOLLY=$(BIOS_HOLLY) -I$(RUNTIME_SRC)" \
		--Mdir "$(BUILD)/bios" $(RTL) $(BIOS_CITY) -F "$(BUILD)/bios/city.f" "$(abspath bios_probe.cpp)"

bios-lpddr4-model:
	mkdir -p "$(BUILD)/bios-lpddr4"
	cp fes_sh4_fsca.hex "$(BUILD)/bios-lpddr4"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(BUILD)/bios-lpddr4"
	$(PYTHON) "$(LPDDR4_BOARD)/build.py" sim --output "$(BUILD)/bios-lpddr4" \
		--rtc-power-on-seconds "$(BIOS_RTC_POWER_ON_SECONDS)" $(if $(filter 1,$(BIOS_BOARD_LOADER)),--board-loader) $(if $(filter 1,$(BIOS_BOARD_GDROM)),--board-gdrom) $(if $(filter 1,$(BIOS_MENU_CONTROLLER)),--menu-controller) $(if $(filter 1,$(BIOS_NATIVE_AICA)),--native-aica) $(if $(filter 1,$(BIOS_AICA_SDRAM)),--aica-sdram)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --savable -Wall $(USER_BREAK_DEFINE) $(if $(filter 1,$(BIOS_STUB_SERIAL)),-DFES_DC_STUB_SERIAL) --top-module $(LPDDR4_TOP) \
		-CFLAGS "-std=c++20 -ffp-contract=off -DFES_BIOS_INTERNAL_HOLLY=1 -DFES_BIOS_AXI_VRAM=1 -DFES_BIOS_BOARD_LOADER=$(BIOS_BOARD_LOADER) -DFES_BIOS_BOARD_GDROM=$(BIOS_BOARD_GDROM) -DFES_BIOS_NATIVE_AICA=$(BIOS_NATIVE_AICA) -DFES_BIOS_AICA_SDRAM=$(BIOS_AICA_SDRAM) -I$(RUNTIME_SRC) -I$(abspath $(LPDDR4_BOARD)) -I$(CURDIR)" \
		--Mdir "$(BUILD)/bios-lpddr4" $(RTL) $(BIOS_CITY) -F "$(BUILD)/bios-lpddr4/city.f" \
		"$(LPDDR4_BOARD)/fes_dreamcast_flash.sv" "$(LPDDR4_BOARD)/fes_dreamcast_vram_axi.sv" \
		$(if $(filter 1,$(BIOS_BOARD_LOADER)),"$(LPDDR4_BOARD)/fes_dreamcast_loader.sv" "$(LPDDR4_BOARD)/fes_dreamcast_pvr_tables.sv") $(if $(filter 1,$(BIOS_BOARD_GDROM)),"$(LPDDR4_BOARD)/fes_dreamcast_gdrom.sv" "$(LPDDR4_BOARD)/fes_dreamcast_aica_trace.sv" "$(LPDDR4_BOARD)/fes_dreamcast_menu_controller.sv") \
		$(if $(filter 1,$(BIOS_NATIVE_AICA)),fes_aica_boot.sv fes_aica_boot_io.sv fes_aica_arm_boot.sv fes_aica_mixer.sv fes_aica_cdda.sv) \
		$(if $(filter 1,$(BIOS_AICA_SDRAM)),"$(LPDDR4_BOARD)/fes_dreamcast_wave_sdram.sv") \
		"$(BUILD)/bios-lpddr4/$(LPDDR4_TOP).sv" "$(abspath bios_probe.cpp)"

bios: bios-model
	rom="$(BIOS_ROM)"; flash="$(BIOS_FLASH)"; \
	case "$$rom" in /*) ;; *) rom="$$(pwd)/$$rom";; esac; \
	if [ -n "$$flash" ]; then \
		case "$$flash" in /*) ;; *) flash="$$(pwd)/$$flash";; esac; \
		set -- "$$flash"; \
	else set --; fi; \
	cd "$(BUILD)/bios" && ./V$(TOP) "$$rom" "$(BIOS_CYCLES)" "$$@"

bios-gdrom-test:
	mkdir -p "$(BUILD)"
	$(CXX) $(CXXFLAGS) -std=c++17 -UNDEBUG -I"$(RUNTIME_SRC)" bios_gdrom_test.cpp -o "$(BUILD)/bios_gdrom_test"
	"$(BUILD)/bios_gdrom_test" "$(BUILD)/gdrom_task_file.img"

.PHONY: yuv-test
yuv-test:
	mkdir -p "$(BUILD)/yuv"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_dreamcast_yuv -CFLAGS "-UNDEBUG" \
		--Mdir "$(BUILD)/yuv" fes_sh4_bram_system.sv "$(abspath yuv_test.cpp)"
	"$(BUILD)/yuv/Vfes_dreamcast_yuv"

pvr-display-test:
	mkdir -p "$(BUILD)/display"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_dreamcast_pvr_display -CFLAGS "-UNDEBUG" \
		--Mdir "$(BUILD)/display" fes_dreamcast_pvr_display.sv "$(abspath pvr_display_test.cpp)"
	"$(BUILD)/display/Vfes_dreamcast_pvr_display"

g1-test:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall \
		--top-module fes_dreamcast_g1_tb --Mdir "$(BUILD)/g1" \
		fes_dreamcast_g1.sv fes_dreamcast_g1_tb.sv
	"$(BUILD)/g1/Vfes_dreamcast_g1_tb"

sq-stage-test:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall \
		--top-module fes_dreamcast_sq_stage_tb --Mdir "$(BUILD)/sq-stage" \
		fes_dreamcast_sq_stage.sv fes_dreamcast_sq_stage_tb.sv
	"$(BUILD)/sq-stage/Vfes_dreamcast_sq_stage_tb"

# The DE25 Dreamcast --stub-serial variant: SCI and SCIF as register stubs.
serial-stub-test:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --assert -Wall -DFES_DC_STUB_SERIAL \
		--top-module fes_sh7091_serial_stub_tb --Mdir "$(BUILD)/serial-stub" $(RTL) fes_sh7091_serial_stub_tb.sv
	"$(BUILD)/serial-stub/Vfes_sh7091_serial_stub_tb"

.PHONY: icache-validity-test
icache-validity-test:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --assert -Wall -DFES_DE25_ICACHE_VALIDITY_TDP \
		--top-module fes_sh4_icache_validity_tb --Mdir "$(BUILD)/icache-validity" \
		fes_sh4_icache.sv fes_sh4_icache_validity_tb.sv
	"$(BUILD)/icache-validity/Vfes_sh4_icache_validity_tb"

test: icache-validity-test bios-gdrom-test yuv-test pvr-display-test sq-stage-test serial-stub-test g1-test
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --assert -Wall $(USER_BREAK_DEFINE) --top-module fes_sh4_tb "-GONE_HOT_STAGE=1'b$(TEST_ONE_HOT_STAGE)" \
		--Mdir "$(BUILD)/$(SIM_DIR)" $(RTL) fes_sh4_icache_tb.sv fes_sh4_mmu_tb.sv fes_sh4_fp_arithmetic_tb.sv fes_sh7091_bsc_tb.sv fes_sh7091_gpio_tb.sv fes_sh7091_cpg_tb.sv fes_sh7091_tmu_tb.sv fes_sh7091_dmac_tb.sv fes_sh7091_rtc_tb.sv fes_sh7091_scif_tb.sv fes_sh7091_sci_tb.sv fes_sh7091_ubc_tb.sv fes_dreamcast_c2dma_tb.sv fes_dreamcast_root_bus_tb.sv fes_dreamcast_g2_tb.sv fes_dreamcast_peripheral_bus_tb.sv fes_sh4_tb.sv fes_sh4_gpr_monitor.sv
	"$(BUILD)/$(SIM_DIR)/Vfes_sh4_tb"

fit: FIT_DIR = $(BUILD)/fit
fit:
	mkdir -p "$(FIT_DIR)"
	cp $(RTL) $(HOLLY_RTL) $(PROJECT) "$(FIT_DIR)"
	cd "$(FIT_DIR)" && FES_QUARTUS_RUN_DIR="$(FIT_DIR)" \
		python3 "$(QUARTUS_JOBS)" run --edition pro --stay --label agilex5-sh4-$@ --cap-minutes 25 -- \
		"$(QUARTUS_ROOTDIR)/bin/quartus_sh" --flow compile $(TOP)

fit-holly: FIT_DIR = $(BUILD)/fit-holly
fit-holly:
	rm -rf "$(FIT_DIR)" && mkdir -p "$(FIT_DIR)"
	cp $(RTL) $(HOLLY_RTL) $(PROJECT) "$(FIT_DIR)"
	cp -r "$(LPDDR4_BOARD)/caption_ip" "$(FIT_DIR)/caption_ip"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(FIT_DIR)"
	python3 -c 'from pathlib import Path; p = Path("$(FIT_DIR)/$(TOP).qsf"); city = [l.strip() for l in Path("$(FIT_DIR)/city.f").read_text().splitlines() if l.strip()]; drop = {"fes_holly_texture.sv"}; lines = [l for l in p.read_text().splitlines() if not any(l.strip() == f"set_global_assignment -name SYSTEMVERILOG_FILE {f}" for f in drop | set(city))]; lines += [f"set_global_assignment -name SYSTEMVERILOG_FILE {f}" for f in city] + ["set_global_assignment -name IP_FILE caption_ip/dsp_add.ip", "set_global_assignment -name IP_FILE caption_ip/dsp_mul.ip", "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_STREAM_RECIPROCAL=1", "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_GOURAUD_RECIPROCAL=1", "set_parameter -name EXTERNAL_MEMORY 1", "set_parameter -name INTERNAL_HOLLY 1"]; p.write_text("\n".join(lines) + "\n")'
	cd "$(FIT_DIR)" && FES_QUARTUS_RUN_DIR="$(FIT_DIR)" \
		python3 "$(QUARTUS_JOBS)" run --edition pro --stay --label agilex5-sh4-$@ --cap-minutes 25 -- \
		"$(QUARTUS_ROOTDIR)/bin/quartus_sh" --flow compile $(TOP)

SH4_CPU_RTL := fes_sh4_icache.sv fes_sh4_dcache.sv fes_sh4_mmu.sv fes_sh4_integer.sv fes_sh4_multiplier.sv fes_sh4_fpu_regs.sv fes_sh4_fp_arithmetic.sv fes_sh4_fp_dot.sv fes_sh4_fsca.sv fes_sh4.sv
HYBRID_RTL := $(filter-out $(SH4_CPU_RTL),$(RTL)) fes_sh4_bridge.sv
HYBRID_COSIM_RTL := $(filter-out fes_sh7091.sv $(TOP).sv,$(HYBRID_RTL))
APPCORE_SH4 := ../../cpu/sh4_appcore
APPCORE_INC := ../../../../../FogCast/appcore/include

fit-holly-hybrid: FIT_DIR = $(BUILD)/fit-holly-hybrid
fit-holly-hybrid:
	rm -rf "$(FIT_DIR)" && mkdir -p "$(FIT_DIR)"
	cp $(HYBRID_RTL) $(HOLLY_RTL) $(PROJECT) "$(FIT_DIR)"
	cp -r "$(LPDDR4_BOARD)/caption_ip" "$(FIT_DIR)/caption_ip"
	$(PYTHON) -B stage_hybrid.py "$(FIT_DIR)"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(FIT_DIR)"
	python3 -c 'from pathlib import Path; p = Path("$(FIT_DIR)/$(TOP).qsf"); city = [l.strip() for l in Path("$(FIT_DIR)/city.f").read_text().splitlines() if l.strip()]; drop = set("$(SH4_CPU_RTL)".split()) | {"fes_holly_texture.sv"} | set(city); lines = [l for l in p.read_text().splitlines() if not any(l.strip() == f"set_global_assignment -name SYSTEMVERILOG_FILE {f}" for f in drop)]; lines += [f"set_global_assignment -name SYSTEMVERILOG_FILE {f}" for f in city] + ["set_global_assignment -name SYSTEMVERILOG_FILE fes_sh4_bridge.sv", "set_global_assignment -name IP_FILE caption_ip/dsp_add.ip", "set_global_assignment -name IP_FILE caption_ip/dsp_mul.ip", "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_STREAM_RECIPROCAL=1", "set_global_assignment -name VERILOG_MACRO FES_DE25_HOLLY_GOURAUD_RECIPROCAL=1", "set_parameter -name EXTERNAL_MEMORY 1", "set_parameter -name INTERNAL_HOLLY 1"]; p.write_text("\n".join(lines) + "\n")'
	cd "$(FIT_DIR)" && FES_QUARTUS_RUN_DIR="$(FIT_DIR)" \
		python3 "$(QUARTUS_JOBS)" run --edition pro --stay --label agilex5-sh4-$@ --cap-minutes 25 -- \
		"$(QUARTUS_ROOTDIR)/bin/quartus_sh" --flow compile $(TOP)

hybrid-holly-cosim:
	rm -rf "$(BUILD)/hybrid-holly-cosim" && mkdir -p "$(BUILD)/hybrid-holly-cosim"
	$(PYTHON) -B stage_hybrid.py "$(BUILD)/hybrid-holly-cosim"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(BUILD)/hybrid-holly-cosim"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_interp.c)" -o "$(BUILD)/hybrid-holly-cosim/sh4_interp.o"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_jit_arm64.c)" -o "$(BUILD)/hybrid-holly-cosim/sh4_jit_arm64.o"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_appcore.c)" -o "$(BUILD)/hybrid-holly-cosim/sh4_appcore.o"
	$(VERILATOR) $(VERILATOR_WAIVERS) "$(abspath hybrid_holly_cosim.vlt)" --cc --exe --build -Wall \
		--top-module $(TOP) "-GEXTERNAL_MEMORY=1'b1" "-GINTERNAL_HOLLY=1'b1" \
		-CFLAGS "-std=c++20 -O2 -ffp-contract=off -I$(abspath $(APPCORE_SH4)) -I$(abspath $(APPCORE_INC))" \
		-LDFLAGS "$(BUILD)/hybrid-holly-cosim/sh4_interp.o $(BUILD)/hybrid-holly-cosim/sh4_jit_arm64.o $(BUILD)/hybrid-holly-cosim/sh4_appcore.o" \
		--Mdir "$(BUILD)/hybrid-holly-cosim" $(HYBRID_COSIM_RTL) \
		"$(BUILD)/hybrid-holly-cosim/fes_sh7091.sv" "$(BUILD)/hybrid-holly-cosim/$(TOP).sv" \
		$(BIOS_CITY) -F "$(BUILD)/hybrid-holly-cosim/city.f" \
		"$(abspath hybrid_holly_cosim.cpp)"
	cd "$(BUILD)/hybrid-holly-cosim" && ./V$(TOP)

DE25_SHARED := ../../../../boards/de25nano/shared-rtl

vram-window-tb:
	rm -rf "$(BUILD)/vram-window-tb" && mkdir -p "$(BUILD)/vram-window-tb"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall \
		--top-module fes_holly_vram_window \
		-CFLAGS "-std=c++20 -O2" \
		--Mdir "$(BUILD)/vram-window-tb" \
		fes_holly_vram_window.sv \
		"$(abspath fes_holly_vram_window_tb.cpp)"
	"$(BUILD)/vram-window-tb/Vfes_holly_vram_window"

hybrid-coh-cosim:
	rm -rf "$(BUILD)/hybrid-coh-cosim" && mkdir -p "$(BUILD)/hybrid-coh-cosim"
	$(PYTHON) -B stage_hybrid.py "$(BUILD)/hybrid-coh-cosim"
	PYTHONPATH=../../../.. $(PYTHON) -B ../holly/sim/stage_city.py "$(BUILD)/hybrid-coh-cosim"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_interp.c)" -o "$(BUILD)/hybrid-coh-cosim/sh4_interp.o"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_jit_arm64.c)" -o "$(BUILD)/hybrid-coh-cosim/sh4_jit_arm64.o"
	$(CC) -std=c11 -O2 -ffp-contract=off -Wall -Wextra -Werror \
		-DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait \
		-I"$(abspath $(APPCORE_SH4))" -I"$(abspath $(APPCORE_INC))" \
		-c "$(abspath $(APPCORE_SH4)/sh4_appcore.c)" -o "$(BUILD)/hybrid-coh-cosim/sh4_appcore.o"
	$(VERILATOR) $(VERILATOR_WAIVERS) "$(abspath hybrid_holly_cosim.vlt)" "$(abspath hybrid_coh_cosim.vlt)" --cc --exe --build -Wall \
		--top-module hybrid_coh_cosim_top \
		"-I$(abspath $(DE25_SHARED))" \
		-CFLAGS "-std=c++20 -O2 -ffp-contract=off -DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait -I$(abspath $(APPCORE_SH4)) -I$(abspath $(APPCORE_INC))" \
		-LDFLAGS "$(BUILD)/hybrid-coh-cosim/sh4_interp.o $(BUILD)/hybrid-coh-cosim/sh4_jit_arm64.o $(BUILD)/hybrid-coh-cosim/sh4_appcore.o" \
		--Mdir "$(BUILD)/hybrid-coh-cosim" \
		"$(abspath $(DE25_SHARED)/fes_de25_coherent_arena_control.v)" \
		"$(abspath $(DE25_SHARED)/fes_de25_coherent_arena.v)" \
		fes_sh4_sq_dma.sv \
		fes_holly_vram_window.sv \
		hybrid_coh_cosim_top.sv \
		$(HYBRID_COSIM_RTL) \
		"$(BUILD)/hybrid-coh-cosim/fes_sh7091.sv" "$(BUILD)/hybrid-coh-cosim/$(TOP).sv" \
		$(BIOS_CITY) -F "$(BUILD)/hybrid-coh-cosim/city.f" \
		"$(abspath hybrid_coh_cosim.cpp)"
	cd "$(BUILD)/hybrid-coh-cosim" && ./Vhybrid_coh_cosim_top

CROSS_COMPILE ?= sh4-linux-gnu-
.PHONY: gdrom-read-test
gdrom-read-test: bios-lpddr4-model
	$(CROSS_COMPILE)as -little -o "$(BUILD)/gdrom_read.o" gdrom_read.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_read.o" "$(BUILD)/gdrom_read.bin"
	python3 gdrom_read_test.py "$(BUILD)" "$(CROSS_COMPILE)nm"

GDROM_ISO_TOOL ?= genisoimage
# The retail BIOS needs nearly 7 billion cycles before the diagnostic draws.
# Allow time for a larger application transfer, KOS startup and two renders.
gdrom-app-boot-test: GDROM_BOOT_CYCLES ?= 8000000000
GDROM_BOOT_CYCLES ?= 7000000000
.PHONY: gdrom-boot-test gdrom-app-boot-test
# Use the same date for the simulated AICA clock and diagnostic flash.
gdrom-app-boot-test: BIOS_BOARD_GDROM = 1
gdrom-app-boot-test gdrom-boot-test: BIOS_RTC_POWER_ON_SECONDS = 2427285600
gdrom-boot-test: $(BUILD)/gdrom_boot_payload.bin
$(BUILD)/gdrom_boot_payload.bin: gdrom_boot_payload.s
	mkdir -p "$(BUILD)"
	$(CROSS_COMPILE)as -little -o "$(BUILD)/gdrom_boot_payload.o" gdrom_boot_payload.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_boot_payload.o" "$(BUILD)/gdrom_boot_payload.bin"
gdrom-app-boot-test gdrom-boot-test: bios-lpddr4-model
	$(CROSS_COMPILE)as -little -o "$(BUILD)/gdrom_bootstrap.o" gdrom_bootstrap.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_bootstrap.o" "$(BUILD)/gdrom_bootstrap.bin"
	$(PYTHON) gdrom_boot_test.py "$(BUILD)" "$(BIOS_ROM)" --iso-tool "$(GDROM_ISO_TOOL)" \
		--cycles "$(GDROM_BOOT_CYCLES)" --rtc-seconds "$(BIOS_RTC_POWER_ON_SECONDS)" $(if $(filter gdrom-app-boot-test,$@),--application "$(APP_BINARY)")

.PHONY: gdrom-quad-fast-test gdrom-quad-boot-test
gdrom-quad-fast-test gdrom-quad-boot-test: BIOS_BOARD_GDROM = 1
gdrom-quad-fast-test gdrom-quad-boot-test: BIOS_RTC_POWER_ON_SECONDS = 2427285600
gdrom-quad-fast-test gdrom-quad-boot-test: bios-lpddr4-model
	$(CROSS_COMPILE)as -little -o "$(BUILD)/gdrom_quad.o" gdrom_quad.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_quad.o" "$(BUILD)/gdrom_quad.bin"
	$(CROSS_COMPILE)as -little -I "$(BUILD)" -o "$(BUILD)/gdrom_quad_start.o" gdrom_quad_start.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_quad_start.o" "$(BUILD)/gdrom_quad_start.bin"
	$(CROSS_COMPILE)as -little -o "$(BUILD)/gdrom_bootstrap.o" gdrom_bootstrap.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/gdrom_bootstrap.o" "$(BUILD)/gdrom_bootstrap.bin"
	$(PYTHON) gdrom_quad_test.py "$(BUILD)" $(if $(filter gdrom-quad-boot-test,$@),--bios "$(BIOS_ROM)" --iso-tool "$(GDROM_ISO_TOOL)")
