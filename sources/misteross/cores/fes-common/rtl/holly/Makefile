VERILATOR ?= verilator
PYTHON ?= python3
VERILATOR_WAIVERS = $(shell $(PYTHON) ../../../../scripts/verilator_waivers.py "$(VERILATOR)") ../../../../sim/dreamcast.vlt
QUARTUS_ROOTDIR ?= /data/altera_pro/26.3/quartus
BUILD_DIR ?= ../../../../../../out/holly
BUILD := $(abspath $(BUILD_DIR))
TOP ?= fes_holly_opaque
RTL := fes_holly_tile.sv fes_holly_fog.sv fes_holly_mip_affine.sv fes_holly_triangle.sv fes_holly_opaque.sv fes_holly_texture.sv fes_holly_plod_setup.sv fes_holly_plod_qfifo.sv narrow_vote_pipe.sv fes_holly_texture_cache.sv fes_holly_framebuffer.sv
REGION_RTL := fes_holly_coords.sv fes_holly_page_epoch_table.sv fes_holly_batch_epoch_watch.sv fes_holly_vertex_batch_payload.sv fes_holly_region.sv
FRAME_RTL := $(REGION_RTL) fes_holly_bin.sv fes_holly_region_line.sv fes_holly_ta.sv fes_holly_frame.sv
QUARTUS_JOBS := $(abspath ../../../../scripts/quartus_jobs.py)

HOLLY_TESTS := tile fog mip_affine opaque framebuffer texture_cache texture texture_stream gouraud intensity ta_float sprite guard_band depth visibility visibility_pair bin sort region_batch region_line modifier_roster isp_reset mate_q mate_qfifo quad_lod

# The frame and raster consume the extra ports of the derived City sampler.
# The stream bench exercises the stock texture interface separately.
CITY := $(BUILD)/city
CITY_RTL = $(FRAME_RTL) $(filter-out fes_holly_texture.sv,$(RTL)) -F "$(CITY)/city.f"
CITY_FLAGS := -DFES_DE25_HOLLY_STREAM_RECIPROCAL=1 -DFES_DE25_HOLLY_GOURAUD_RECIPROCAL=1
CITY_TESTS := tile visibility_pair opaque texture gouraud intensity sprite guard_band isp_reset

.PHONY: test $(addprefix test-,$(HOLLY_TESTS)) ta-replay-model frame-replay-model frame-walk-profile fit
test: $(addprefix test-,$(HOLLY_TESTS)) test-fp32_depth test-region_grid

test-sort: RTL += $(REGION_RTL)
test-region_batch: RTL := $(REGION_RTL)
test-quad_lod: RTL := fes_holly_quad_lod.sv
test-mate_q: RTL := narrow_vote_pipe.sv

test-bin: RTL := fes_holly_bin.sv
test-region_line: RTL += fes_holly_region_line.sv
test-modifier_roster: RTL := fes_holly_modifier_roster.sv
test-ta_float: RTL += fes_holly_coords.sv fes_holly_ta.sv

$(addprefix test-,$(filter-out $(CITY_TESTS),$(HOLLY_TESTS))): test-%:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall --top-module fes_holly_$*_tb \
		--Mdir "$(BUILD)/sim-$*" $(RTL) fes_holly_$*_tb.sv
	"$(BUILD)/sim-$*/Vfes_holly_$*_tb"

.PHONY: test-region_grid
test-region_grid:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert -Wall \
		+define+FES_DE25_HOLLY_FP_DEPTH=1 --top-module fes_holly_region_batch_tb \
		--Mdir "$(BUILD)/sim-region_grid" $(REGION_RTL) fes_holly_region_batch_tb.sv
	"$(BUILD)/sim-region_grid/Vfes_holly_region_batch_tb"

.PHONY: test-fp32_depth
test-fp32_depth:
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --assert --top-module holly_depth_raster \
		--Mdir "$(BUILD)/sim-fp32_depth" -CFLAGS "-std=c++20 -ffp-contract=off -UNDEBUG" \
		sim/fp32_atoms.sv holly_point_recip_normal.sv holly_depth_setup.sv \
		holly_depth_sample_stream.sv holly_depth_raster.sv "$(abspath sim/fp32_atoms.cpp)" "$(abspath sim/fp32_depth.cpp)"
	"$(BUILD)/sim-fp32_depth/Vholly_depth_raster"

.PHONY: stage-city city-frame-replay-model city-frame-replay-fixed
stage-city:
	PYTHONPATH=../../../.. $(PYTHON) -B sim/stage_city.py "$(CITY)"

$(addprefix test-,$(CITY_TESTS)): test-%: stage-city
	$(VERILATOR) $(VERILATOR_WAIVERS) --binary --timing --timescale 1ns/1ps --assert $(CITY_FLAGS) \
		--top-module fes_holly_$*_tb --Mdir "$(CITY)/sim-$*" $(CITY_RTL) \
		$(if $(filter isp_reset,$*),../sh4/fes_dreamcast_pvr_display.sv) fes_holly_$*_tb.sv
	cd "$(CITY)" && "./sim-$*/Vfes_holly_$*_tb"

city-frame-replay-model: CITY_DEPTH := -DFES_DE25_HOLLY_FP_DEPTH=1
city-frame-replay-model city-frame-replay-fixed: stage-city
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --assert --top-module fes_holly_frame \
		--Mdir "$(CITY)/$@" -CFLAGS "-std=c++20 -ffp-contract=off -UNDEBUG" $(CITY_FLAGS) $(CITY_DEPTH) \
		"-GMODIFIER_VOLUMES=1'b1" "-GCAPTION_ENABLE=1'b1" "-GCAPTION_VQ_ENABLE=1'b1" \
		"-GDIRECT_PROJECTED_MIP=1'b1" "-GPROJECTED_VQ64_MIP=1'b1" \
		$(CITY_RTL) sim/fp32_atoms.sv "$(abspath sim/fp32_atoms.cpp)" "$(abspath frame_replay.cpp)"

REPLAY_RTL = ../../../../sim/dreamcast-replay.vlt $(CITY_FLAGS) $(CITY_RTL) \
	sim/fp32_atoms.sv "$(abspath sim/fp32_atoms.cpp)"

ta-replay-model: stage-city
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_holly_opaque \
		--Mdir "$(BUILD)/ta-replay" -CFLAGS "-std=c++20 -ffp-contract=off -UNDEBUG" $(REPLAY_RTL) "$(abspath ta_tile_replay.cpp)"

frame-walk-profile: RTL += frame_walk_profile.sv
frame-walk-profile: frame-replay-model

frame-replay-model: stage-city
	mkdir -p "$(BUILD)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -Wall --top-module fes_holly_frame \
		--Mdir "$(BUILD)/frame-replay" -CFLAGS "-std=c++20 -ffp-contract=off -UNDEBUG" $(REPLAY_RTL) "$(abspath frame_replay.cpp)"

fit:
	mkdir -p "$(BUILD)/fit"
	cp $(RTL) $(addprefix $(TOP).,qpf qsf sdc) "$(BUILD)/fit"
	cd "$(BUILD)/fit" && FES_QUARTUS_RUN_DIR="$(BUILD)/fit" \
		python3 "$(QUARTUS_JOBS)" run --edition pro --stay --label "$(TOP)" --cap-minutes 20 -- \
		"$(QUARTUS_ROOTDIR)/bin/quartus_sh" --flow compile $(TOP)
