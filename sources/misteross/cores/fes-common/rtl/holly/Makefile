VERILATOR ?= verilator
PYTHON ?= python3
VERILATOR_WAIVERS = $(shell $(PYTHON) ../../../../scripts/verilator_waivers.py "$(VERILATOR)")
QUARTUS_ROOTDIR ?= /data/altera_pro/26.3/quartus
BUILD_DIR ?= ../../../../../../out/holly
BUILD := $(abspath $(BUILD_DIR))
TOP ?= fes_holly_opaque
RTL := fes_holly_tile.sv fes_holly_fog.sv fes_holly_mip_affine.sv fes_holly_triangle.sv fes_holly_opaque.sv fes_holly_texture.sv fes_holly_texture_cache.sv fes_holly_framebuffer.sv
REGION_RTL := fes_holly_coords.sv fes_holly_page_epoch_table.sv fes_holly_batch_epoch_watch.sv fes_holly_vertex_batch_payload.sv fes_holly_region.sv
FRAME_RTL := $(REGION_RTL) fes_holly_bin.sv fes_holly_region_line.sv fes_holly_ta.sv fes_holly_frame.sv
QUARTUS_JOBS := $(abspath ../../../../scripts/quartus_jobs.py)

.PHONY: test test-tile test-fog test-mip_affine test-opaque test-framebuffer test-texture_cache test-texture test-texture_stream test-gouraud test-intensity test-sprite test-guard_band test-visibility test-bin test-sort test-region_batch test-region_line test-isp_reset ta-replay-model frame-replay-model frame-walk-profile fit
test: test-tile test-fog test-mip_affine test-opaque test-framebuffer test-texture_cache test-texture test-texture_stream test-gouraud test-intensity test-sprite test-guard_band test-visibility test-bin test-sort test-region_batch test-region_line test-isp_reset

test-isp_reset: RTL += ../sh4/fes_dreamcast_pvr_display.sv

test-sort test-region_batch: RTL += $(REGION_RTL)

test-bin: RTL += fes_holly_bin.sv
test-region_line: RTL += fes_holly_region_line.sv

test-texture test-gouraud test-intensity test-sprite test-guard_band test-isp_reset: RTL += $(FRAME_RTL)

test-tile test-fog test-mip_affine test-opaque test-framebuffer test-texture_cache test-texture test-texture_stream test-gouraud test-intensity test-sprite test-guard_band test-visibility test-bin test-sort test-region_batch test-region_line test-isp_reset: test-%:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_holly_$*_tb \
		--Mdir "$(BUILD)/sim-$*" $(RTL) fes_holly_$*_tb.sv
	"$(BUILD)/sim-$*/Vfes_holly_$*_tb"

ta-replay-model:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_holly_opaque \
		--Mdir "$(BUILD)/ta-replay" -CFLAGS -std=c++20 $(RTL) "$(abspath ta_tile_replay.cpp)"

frame-walk-profile: RTL += frame_walk_profile.sv
frame-walk-profile: frame-replay-model

frame-replay-model:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_holly_frame \
		--Mdir "$(BUILD)/frame-replay" $(RTL) $(FRAME_RTL) "$(abspath frame_replay.cpp)"

fit:
	mkdir -p "$(BUILD)/fit"
	cp $(RTL) $(addprefix $(TOP).,qpf qsf sdc) "$(BUILD)/fit"
	cd "$(BUILD)/fit" && FES_QUARTUS_RUN_DIR="$(BUILD)/fit" \
		python3 "$(QUARTUS_JOBS)" run --edition pro --label "$(TOP)" --cap-minutes 20 -- \
		"$(QUARTUS_ROOTDIR)/bin/quartus_sh" --flow compile $(TOP)
