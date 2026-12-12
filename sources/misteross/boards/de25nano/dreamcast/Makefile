PYTHON ?= python3
CROSS_COMPILE ?= sh4-linux-gnu-
QUARTUS_ROOTDIR ?= /data/altera_pro/26.3/quartus
VENDOR_ARCHIVE ?= /data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
MANAGED_PACKAGE ?= 0
MANAGED_SEED ?= 1
MANAGED_GDROM ?= 0
MANAGED_NATIVE_AICA ?= 0
MANAGED_AICA_SDRAM ?= 0
MANAGED_LIVE_VIDEO ?= 0
MANAGED_WIP ?= 0
HPS_CXX ?= aarch64-linux-g++
VERILATOR ?= verilator
VERILATOR_WAIVERS = $(shell $(PYTHON) ../../../scripts/verilator_waivers.py "$(VERILATOR)")
BUILD_DIR ?= ../../../../../out/de25-dreamcast
BUILD := $(abspath $(BUILD_DIR))
JOBS := ../../../scripts/quartus_jobs.py
SH4 := ../../../cores/fes-common/rtl/sh4
RUNTIME := $(abspath ../../../../libmister-runtime)

.PHONY: project fit fit-managed sim readback-images test-readback test-loader test-wram-clear test-gdrom-mailbox test-aica-boot-io test-aica-boot test-aica-mixer test-aica-wet test-aica-wet-arm test-aica-wave-service test-aica-sdram test-aica-mixer-sdram test-aica-i2s test-live-video test-frameburst gdrom-hps
project:
	$(PYTHON) build.py project --output "$(BUILD)/project" --vendor-archive "$(VENDOR_ARCHIVE)"

fit:
	mkdir -p "$(BUILD)"
	test "$$(df -BG --output=avail "$(BUILD)" | tail -1 | tr -d ' G')" -ge 30
	FES_QUARTUS_RUN_DIR="$(BUILD)" $(PYTHON) "$(JOBS)" run --edition pro \
		--label de25-dreamcast-lpddr4 --cap-minutes 35 -- \
		$(PYTHON) build.py build --output "$(BUILD)/fit" \
		--vendor-archive "$(VENDOR_ARCHIVE)" --quartus-root "$(QUARTUS_ROOTDIR)"

fit-managed:
	mkdir -p "$(BUILD)"
	FES_QUARTUS_RUN_DIR="$(BUILD)" $(PYTHON) "$(JOBS)" run --edition pro \
		--label de25-dreamcast-managed --cap-minutes 35 -- \
		$(PYTHON) managed.py build --output "$(BUILD)/fit-managed" \
		--vendor-archive "$(VENDOR_ARCHIVE)" --quartus-root "$(QUARTUS_ROOTDIR)" --seed "$(MANAGED_SEED)" \
		$(if $(filter 1,$(MANAGED_PACKAGE)),--package) $(if $(filter 1,$(MANAGED_GDROM)),--gdrom) \
		$(if $(filter 1,$(MANAGED_NATIVE_AICA)),--native-aica) \
		$(if $(filter 1,$(MANAGED_AICA_SDRAM)),--aica-sdram) \
		$(if $(filter 1,$(MANAGED_LIVE_VIDEO)),--live-video) $(if $(filter 1,$(MANAGED_WIP)),--wip)

test-frameburst:
	mkdir -p "$(BUILD)/frameburst"
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_dreamcast_frameburst_tb \
		--Mdir "$(BUILD)/frameburst" fes_dreamcast_flash.sv fes_dreamcast_vram_axi.sv $(SH4)/../holly/fes_holly_region_line.sv fes_dreamcast_frameburst_tb.sv
	"$(BUILD)/frameburst/Vfes_dreamcast_frameburst_tb"

test-live-video:
	mkdir -p "$(BUILD)/live-video"
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_dreamcast_live_video_tb \
		--Mdir "$(BUILD)/live-video" fes_dreamcast_scanout.sv fes_dreamcast_video_read.sv fes_dreamcast_live_video_tb.sv
	"$(BUILD)/live-video/Vfes_dreamcast_live_video_tb"

test-wram-clear:
	mkdir -p "$(BUILD)/wram-clear"
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_dreamcast_wram_clear_tb \
		--Mdir "$(BUILD)/wram-clear" fes_dreamcast_flash.sv fes_dreamcast_vram_axi.sv fes_dreamcast_loader.sv fes_dreamcast_wram_clear_tb.sv
	"$(BUILD)/wram-clear/Vfes_dreamcast_wram_clear_tb"

test-gdrom-mailbox:
	mkdir -p "$(BUILD)/gdrom-mailbox"
	$(VERILATOR) --cc --exe --build -j 2 -Wall --top-module fes_dreamcast_gdrom \
		--Mdir "$(BUILD)/gdrom-mailbox" -CFLAGS "-UNDEBUG -I$(RUNTIME)/src" \
		fes_dreamcast_gdrom.sv fes_dreamcast_aica_trace.sv fes_dreamcast_menu_controller.sv "$(abspath gdrom_mailbox_test.cpp)"
	"$(BUILD)/gdrom-mailbox/Vfes_dreamcast_gdrom" "$(BUILD)/gdrom-mailbox/diagnostic.gdi"
	$(VERILATOR) --assert --cc --exe --build -j 2 -Wall -DFES_DE25_GDROM_SNAPSHOT_M20K --top-module fes_dreamcast_gdrom \
		--Mdir "$(BUILD)/gdrom-mailbox-m20k" -CFLAGS "-UNDEBUG -I$(RUNTIME)/src" \
		fes_dreamcast_gdrom.sv fes_dreamcast_profile_m20k.sv sim/altsyncram.sv \
		fes_dreamcast_aica_trace.sv fes_dreamcast_menu_controller.sv "$(abspath gdrom_mailbox_test.cpp)"
	"$(BUILD)/gdrom-mailbox-m20k/Vfes_dreamcast_gdrom" "$(BUILD)/gdrom-mailbox-m20k/diagnostic.gdi"


test-aica-boot-io:
	mkdir -p "$(BUILD)/aica-boot-io"
	$(VERILATOR) --cc --exe --build -j 2 -Wall --top-module fes_aica_boot_io \
		--Mdir "$(BUILD)/aica-boot-io" -CFLAGS "-UNDEBUG -I$(RUNTIME)/src" \
		"$(SH4)/fes_aica_boot_io.sv" "$(abspath aica_boot_io_test.cpp)"
	"$(BUILD)/aica-boot-io/Vfes_aica_boot_io"

AICA_SRC = $(addprefix $(SH4)/,fes_aica_boot_io.sv fes_aica_arm_boot.sv fes_aica_boot.sv fes_aica_mixer.sv)
AICA_WET_SRC = $(addprefix $(SH4)/,fes_aica_boot_wet.sv wet_voice_mixer.sv fes_aica_attack_divide.sv \
	observed_aica_dsp.sv aica_dsp_regs.sv banked_dsp.sv mixs_epoch_ram.sv aica_wet_pcm.sv)

test-aica-wet-arm:
	mkdir -p "$(BUILD)/aica-wet-arm"
	$(PYTHON) sim/aica_wet_arm_program.py "$(BUILD)/aica-wet-arm/program.bin"
	$(VERILATOR) $(VERILATOR_WAIVERS) --assert --cc --exe --build -j 2 -Wall \
		-Wno-PINCONNECTEMPTY -Wno-UNUSEDSIGNAL +define+FES_WET_OBSERVE \
		--top-module fes_aica_boot_wet "-GMIX_AUDIO=1'b1" "-GWET_DSP=1'b1" \
		--Mdir "$(BUILD)/aica-wet-arm" -CFLAGS -UNDEBUG $(AICA_SRC) $(AICA_WET_SRC) \
		"$(abspath sim/aica_wet_arm_test.cpp)"
	"$(BUILD)/aica-wet-arm/Vfes_aica_boot_wet" "$(BUILD)/aica-wet-arm/program.bin"

test-aica-wet: test-aica-wet-arm
	mkdir -p "$(BUILD)/aica-wet"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall -j 2 \
		-Wno-PINCONNECTEMPTY -Wno-BLKSEQ -Wno-UNUSEDSIGNAL \
		+define+FES_WET_OBSERVE --top-module aica_wet_tb --Mdir "$(BUILD)/aica-wet" \
		$(AICA_SRC) $(AICA_WET_SRC) sim/aica_wet_tb.sv
	"$(BUILD)/aica-wet/Vaica_wet_tb"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall -j 2 \
		-Wno-PINCONNECTEMPTY --top-module aica_dsp_memory_tb --Mdir "$(BUILD)/aica-wet-memory" \
		$(SH4)/banked_dsp.sv sim/aica_dsp_memory_tb.sv
	"$(BUILD)/aica-wet-memory/Vaica_dsp_memory_tb"


test-aica-boot:
	mkdir -p "$(BUILD)/aica-boot"
	$(VERILATOR) --cc --exe --build -j 2 -Wall --top-module fes_aica_boot \
		--Mdir "$(BUILD)/aica-boot" -CFLAGS -UNDEBUG \
		$(AICA_SRC) \
		"$(abspath aica_boot_test.cpp)"
	"$(BUILD)/aica-boot/Vfes_aica_boot" $(if $(AICA_WAVE_IMAGE),"$(AICA_WAVE_IMAGE)")

test-aica-mixer:
	mkdir -p "$(BUILD)/aica-mixer"
	$(VERILATOR) --assert --cc --exe --build -j 2 -Wall --top-module fes_aica_boot "-GMIX_AUDIO=1'b1" \
		--Mdir "$(BUILD)/aica-mixer" -CFLAGS -UNDEBUG $(AICA_SRC) "$(abspath aica_mixer_test.cpp)"
	"$(BUILD)/aica-mixer/Vfes_aica_boot" $(if $(and $(AICA_FLYCAST_STATE),$(AICA_FLYCAST_PCM)),"$(AICA_FLYCAST_STATE)" "$(AICA_FLYCAST_PCM)")

SDRAM := $(SH4)/../sdram
SDRAM_SIM := $(SH4)/../../sim/sdram
WAVE_SDRAM_SRC = "$(SDRAM)/fes_sdram.v" "$(SDRAM)/fes_sdram_de25.v" \
	"$(SDRAM_SIM)/fes_sdram_chip.v" "$(SDRAM_SIM)/fes_sdram_bench.v" \
	fes_dreamcast_wave_sdram.sv fes_dreamcast_wave_sdram_tb.sv
WAVE_SDRAM_FLAGS = $(VERILATOR_WAIVERS) --binary --timing --timescale 1ps/1ps --assert -Wall \
	-Wno-PINCONNECTEMPTY -Wno-BLKSEQ -Wno-WIDTHEXPAND -Wno-WIDTHTRUNC -Wno-UNUSEDSIGNAL \
	--top-module fes_dreamcast_wave_sdram_tb
test-aica-sdram:
	mkdir -p "$(BUILD)/aica-sdram"
	$(VERILATOR) $(WAVE_SDRAM_FLAGS) --Mdir "$(BUILD)/aica-sdram" $(WAVE_SDRAM_SRC)
	"$(BUILD)/aica-sdram/Vfes_dreamcast_wave_sdram_tb"

# Focused demand-read guard, voice/ring concurrency and snoop test.
.PHONY: test-aica-wave-lookahead
test-aica-wave-lookahead:
	mkdir -p "$(BUILD)/aica-wave-lookahead"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --assert -Wall -j 2 \
		-Wno-PINCONNECTEMPTY -Wno-BLKSEQ -Wno-UNUSEDSIGNAL --timescale 1ns/1ps --top-module aica_wave_lookahead_tb \
		--Mdir "$(BUILD)/aica-wave-lookahead" sim/aica_wave_lookahead_tb.sv \
		fes_aica_wave_lookahead.sv fes_wave_dc_fifo.sv
	"$(BUILD)/aica-wave-lookahead/Vaica_wave_lookahead_tb"

# Synthetic protocol/data controls for the optional AICA wave service.
test-aica-wave-service: test-aica-wave-lookahead
	mkdir -p "$(BUILD)/aica-wave-service"
	$(VERILATOR) $(filter-out --top-module fes_dreamcast_wave_sdram_tb,$(WAVE_SDRAM_FLAGS)) \
		--top-module aica_wave_service_queue_tb --Mdir "$(BUILD)/aica-wave-service/queue" \
		sim/aica_wave_service_queue_tb.sv fes_aica_wave_store_queue.sv
	"$(BUILD)/aica-wave-service/queue/Vaica_wave_service_queue_tb"
	$(VERILATOR) $(filter-out --top-module fes_dreamcast_wave_sdram_tb,$(WAVE_SDRAM_FLAGS)) \
		--top-module aica_wave_service_bridge_tb --Mdir "$(BUILD)/aica-wave-service/bridge" \
		sim/aica_wave_service_bridge_tb.sv fes_dreamcast_wave_service_bridge.sv
	"$(BUILD)/aica-wave-service/bridge/Vaica_wave_service_bridge_tb"
	$(VERILATOR) $(filter-out --top-module fes_dreamcast_wave_sdram_tb,$(WAVE_SDRAM_FLAGS)) \
		--top-module aica_wave_service_pin_tb --Mdir "$(BUILD)/aica-wave-service/pin" \
		-Wno-SYNCASYNCNET -y . -y "$(SH4)" sim/aica_wave_service_pin_tb.sv \
		$(filter-out fes_dreamcast_wave_sdram_tb.sv,$(WAVE_SDRAM_SRC))
	@set -e; for scenario in race normal saturation saturation-reset reset-prefix reset-last reset-pin timeout-prefix timeout-last timeout-pin; do \
		"$(BUILD)/aica-wave-service/pin/Vaica_wave_service_pin_tb" +scenario=$$scenario; \
	done

# Opt-in PCM16 boundary and contended wave-service deadlines, entirely synthetic.
.PHONY: test-aica-wave-deadline
test-aica-wave-deadline:
	mkdir -p "$(BUILD)/aica-wave-deadline"
	$(VERILATOR) $(filter-out --top-module fes_dreamcast_wave_sdram_tb,$(WAVE_SDRAM_FLAGS)) \
		--top-module aica_wave_service_deadline_tb --Mdir "$(BUILD)/aica-wave-deadline" \
		-Wno-SYNCASYNCNET +define+FES_WET_OBSERVE -j 2 -y . -y "$(SH4)" sim/aica_wave_service_deadline_tb.sv \
		$(filter-out fes_dreamcast_wave_sdram_tb.sv,$(WAVE_SDRAM_SRC))
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb"
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb" +alias_sets
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb" +ring_traffic
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb" +ring_traffic +alias_sets
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb" +ring_traffic +bulk_pressure
	"$(BUILD)/aica-wave-deadline/Vaica_wave_service_deadline_tb" +ring_traffic +bulk_pressure +alias_sets

test-aica-mixer-sdram:
	mkdir -p "$(BUILD)/aica-mixer-sdram"
	$(VERILATOR) $(WAVE_SDRAM_FLAGS) "-GMIX_AUDIO=1'b1" --Mdir "$(BUILD)/aica-mixer-sdram" $(WAVE_SDRAM_SRC) $(AICA_SRC)
	"$(BUILD)/aica-mixer-sdram/Vfes_dreamcast_wave_sdram_tb"

test-aica-i2s:
	mkdir -p "$(BUILD)/aica-i2s"
	$(VERILATOR) $(WAVE_SDRAM_FLAGS) "-GMIX_AUDIO=1'b1" "-GI2S_AUDIO=1'b1" --Mdir "$(BUILD)/aica-i2s" \
		$(WAVE_SDRAM_SRC) $(AICA_SRC) fes_dreamcast_audio.sv fes_dreamcast_audio_rate.sv \
		"$(SH4)/../fes_audio_i2s.v" sim/av_pll.sv
	"$(BUILD)/aica-i2s/Vfes_dreamcast_wave_sdram_tb"
	mkdir -p "$(BUILD)/aica-audio-cdc"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ps/1ps --assert -Wall -Wno-BLKSEQ -Wno-UNUSEDSIGNAL -Wno-SYNCASYNCNET \
		--top-module aica_audio_cdc_tb --Mdir "$(BUILD)/aica-audio-cdc" \
		sim/aica_audio_cdc_tb.sv fes_dreamcast_audio.sv fes_dreamcast_audio_rate.sv "$(SH4)/../fes_audio_i2s.v" sim/av_pll.sv
	"$(BUILD)/aica-audio-cdc/Vaica_audio_cdc_tb"

# Asset-free GAPC aperture, related-domain packet, and host-reader checks.
.PHONY: test-gapc test-gapc-sh4 gapc-hps
GAPC_TEST_RTL := fes_dreamcast_gap_bridge.sv fes_dreamcast_gap_histogram.sv \
	fes_dreamcast_gap_cpu_profile.sv fes_dreamcast_gap_cpu_transport.sv
GAPC_TEST_FLAGS := --binary --timing --assert --timescale 1ns/1ps -Wall -j 2

test-gapc: test-gapc-sh4
	mkdir -p "$(BUILD)/gapc-packet" "$(BUILD)/gapc-aperture" "$(BUILD)/gapc-join"
	$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) --top-module gapc_join_tb \
		-Wno-DECLFILENAME -Wno-PINCONNECTEMPTY --Mdir "$(BUILD)/gapc-join" \
		sim/gapc_join_tb.sv gapc_roles.sv fes_dreamcast_gap_related.sv $(GAPC_TEST_RTL)
	"$(BUILD)/gapc-join/Vgapc_join_tb"
	$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) --top-module gapc_late_pc_tb \
		-Wno-DECLFILENAME -Wno-PINCONNECTEMPTY --Mdir "$(BUILD)/gapc-late-pc" \
		sim/gapc_late_pc_tb.sv fes_dreamcast_gap_related.sv
	"$(BUILD)/gapc-late-pc/Vgapc_late_pc_tb"
	$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) --top-module gapc_packet_tb \
		-Wno-DECLFILENAME --Mdir "$(BUILD)/gapc-packet" sim/gapc_packet_tb.sv gapc_roles.sv $(GAPC_TEST_RTL)
	"$(BUILD)/gapc-packet/Vgapc_packet_tb"
	@set -e; for mode in ordinary m20k; do \
		dir="$(BUILD)/gapc-aperture/$$mode"; mkdir -p "$$dir"; macro=; memory=; \
		if [ "$$mode" = m20k ]; then \
			macro=-DFES_DE25_GDROM_SNAPSHOT_M20K; memory="fes_dreamcast_profile_m20k.sv sim/altsyncram.sv"; \
		fi; \
		$(VERILATOR) -E -P $$macro fes_dreamcast_gdrom.sv > "$$dir/stock.sv.pp"; \
		sed 's/module fes_dreamcast_gdrom (/module fes_dreamcast_gdrom_stock (/' \
			"$$dir/stock.sv.pp" > "$$dir/fes_dreamcast_gdrom_stock.sv"; \
		$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) -DFES_DC_GAPC_DIAGNOSTIC $$macro \
			-Wno-PINMISSING -Wno-PINCONNECTEMPTY -Wno-UNUSEDSIGNAL -Wno-DECLFILENAME \
			--top-module gapc_aperture_tb --Mdir "$$dir" sim/gapc_aperture_tb.sv \
			"$$dir/fes_dreamcast_gdrom_stock.sv" fes_dreamcast_gdrom.sv fes_dreamcast_aica_trace.sv \
			fes_dreamcast_menu_controller.sv $$memory $(GAPC_TEST_RTL); \
		"$$dir/Vgapc_aperture_tb"; \
	done
	$(CXX) -std=c++17 -Wall -Wextra -Werror -UNDEBUG -I. sim/gapc_read_test.cpp -o "$(BUILD)/gapc-read-test"
	"$(BUILD)/gapc-read-test"
	$(PYTHON) -B -m unittest discover -s sim -p gapc_summary_test.py

test-gapc-sh4:
	mkdir -p "$(BUILD)/gapc-sh4"
	$(PYTHON) -B build.py sim --board-gdrom --gapc-diagnostic --output "$(BUILD)/gapc-sh4"
	$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) -DFES_DC_GAPC_DIAGNOSTIC \
		-Wno-DECLFILENAME -Wno-PINCONNECTEMPTY --top-module gapc_ifill_tb --Mdir "$(BUILD)/gapc-sh4/ifill" \
		gapc_roles.sv "$(BUILD)/gapc-sh4/fes_sh4_icache.sv" sim/gapc_ifill_tb.sv
	"$(BUILD)/gapc-sh4/ifill/Vgapc_ifill_tb"
	cp "$(SH4)/fes_sh4_fsca.hex" "$(BUILD)/gapc-sh4"
	@set -e; for hot in 0 1; do \
		$(VERILATOR) $(VERILATOR_WAIVERS) $(GAPC_TEST_FLAGS) -DFES_DC_GAPC_DIAGNOSTIC \
			-Wno-DECLFILENAME -Wno-PINCONNECTEMPTY --top-module gapc_sh4_detail_tb \
			"-GONE_HOT_STAGE=1'b$$hot" --Mdir "$(BUILD)/gapc-sh4/obj-$$hot" \
			-y "$(SH4)" "$(SH4)/fes_sh4_fp_dot.sv" gapc_roles.sv \
			"$(BUILD)/gapc-sh4/fes_sh4_dcache.sv" "$(BUILD)/gapc-sh4/fes_sh4_icache.sv" \
			"$(BUILD)/gapc-sh4/fes_sh4.sv" sim/gapc_sh4_detail_tb.sv; \
		(cd "$(BUILD)/gapc-sh4" && "./obj-$$hot/Vgapc_sh4_detail_tb"); \
	done

gapc-hps:
	mkdir -p "$(BUILD)"
	$(HPS_CXX) -std=c++17 -O2 -static -Wall -Wextra -Werror \
		-I"$(RUNTIME)/src" -I"$(RUNTIME)/include" gapc_hps.cpp "$(RUNTIME)/src/native/linux/mmio.cpp" \
		-o "$(BUILD)/gapc-hps"

gdrom-hps:
	mkdir -p "$(BUILD)"
	$(HPS_CXX) -std=c++17 -O2 -static -Wall -Wextra -Werror \
		-I"$(RUNTIME)/src" -I"$(RUNTIME)/include" gdrom_hps.cpp "$(RUNTIME)/src/native/linux/mmio.cpp" \
		-o "$(BUILD)/gdrom-hps"

sim:
	$(MAKE) -C "$(SH4)" bios-lpddr4-model BUILD_DIR="$(BUILD)"

readback-images:
	mkdir -p "$(BUILD)"
	$(CROSS_COMPILE)as -little -o "$(BUILD)/vram_readback.o" vram_readback.s
	$(CROSS_COMPILE)objcopy -O binary "$(BUILD)/vram_readback.o" "$(BUILD)/vram_readback.bin"
	PYTHONPATH="$(SH4)" PYTHONDONTWRITEBYTECODE=1 $(PYTHON) -c \
		'from pathlib import Path; from gdrom_boot_test import make_flash; import sys; Path(sys.argv[1]).write_bytes(make_flash(0))' \
		"$(BUILD)/readback-flash.bin"

test-readback: sim readback-images
	@set -e; \
	offset=$$($(CROSS_COMPILE)nm "$(BUILD)/vram_readback.o" | awk '$$3 == "pass" {print $$1}'); \
	pass_pc=$$(printf '%08x' "$$((0xa0000000 + 0x$$offset))"); \
	status=0; \
	cd "$(BUILD)/bios-lpddr4"; \
	./Vfes_de25_dreamcast_system ../vram_readback.bin 250000 > ../readback.log || status=$$?; \
	cat ../readback.log; \
	test "$$status" -eq 5; \
	grep -Eq "last PC $$pass_pc, " ../readback.log

test-loader: readback-images
	$(MAKE) -C "$(SH4)" bios-lpddr4-model BIOS_BOARD_LOADER=1 BUILD_DIR="$(BUILD)/loader"
	cd "$(BUILD)/loader/bios-lpddr4" && \
		./Vfes_de25_dreamcast_system "$(BUILD)/vram_readback.bin" 250000 "$(BUILD)/readback-flash.bin"

.PHONY: test-wram-stream
test-wram-stream:
	mkdir -p "$(BUILD)/wram-stream"
	cp "$(SH4)/fes_sh4_fsca.hex" "$(BUILD)/wram-stream/"
	@set -e; for stream in 0 1; do \
		$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall -j 2 \
			--top-module fes_dreamcast_wram_stream_tb "-GSTREAM=1'b$$stream" \
			-y "$(SH4)" -y "$(SH4)/../holly" --Mdir "$(BUILD)/wram-stream/$$stream" \
			"$(SH4)/../holly/fes_holly_coords.sv" fes_dreamcast_flash.sv fes_dreamcast_vram_axi.sv fes_dreamcast_wram_stream_tb.sv; \
		(cd "$(BUILD)/wram-stream" && ./$$stream/Vfes_dreamcast_wram_stream_tb); \
	done

.PHONY: test-hps-boot test-framebuffer-tool
test-hps-boot:
	mkdir -p "$(BUILD)/hps-boot"
	$(VERILATOR) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_dreamcast_hps_boot_tb \
		--Mdir "$(BUILD)/hps-boot" fes_dreamcast_loader.sv fes_dreamcast_hps_boot.sv fes_dreamcast_hps_boot_tb.sv
	"$(BUILD)/hps-boot/Vfes_dreamcast_hps_boot_tb"

test-framebuffer-tool:
	mkdir -p "$(BUILD)"
	$(CXX) -std=c++17 -O2 -Wall -Wextra -Werror framebuffer_capture_test.cpp -o "$(BUILD)/framebuffer-capture-test"
	"$(BUILD)/framebuffer-capture-test"
