# The Atari ST family's make targets (ADR 0013): simulations, diagnostics, OSS
# builds and its HIP toolchain. The misteross Makefile includes this file; a
# family repository carries it as fes/core.mk.

# Atari 520ST motherboard, shared memory and optional stock-firmware boot.
ST_CORE := cores/fes-atari-st
ST_CPU := cores/fes-common/rtl/m68000
ST_MFP_WAIT_STATES ?= 4
ST_DIAGNOSTIC := $(CURDIR)/build/diagnostics/fes-atari-st
ST_CPU_RTL := $(ST_CPU)/m68000_pkg.sv $(ST_CPU)/m68000_ucode.sv $(ST_CPU)/m68000_decode.sv $(ST_CPU)/m68000_alu.sv \
	$(ST_CPU)/m68000_muldiv.sv $(ST_CPU)/m68000_bus.sv $(ST_CPU)/m68000.sv
ST_VIDEO_RTL := $(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CORE)/rtl/st_video.sv cores/fes-common/rtl/fes_video_part_direct.v \
	cores/fes-common/rtl/fes_video_part_scanlines.v
ST_MACHINE_RTL := $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
	$(ST_CORE)/expansions/st_probe.sv $(ST_VIDEO_RTL) $(ST_CPU_RTL)
ST_IO_RTL := $(ST_CORE)/rtl/st_io.sv $(ST_CORE)/rtl/st_mfp.sv \
	$(ST_CORE)/rtl/st_acia.sv $(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_ym2149.sv $(ST_CORE)/rtl/st_ym_filter.sv $(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv \
	$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv cores/fes-common/rtl/ay/zonx_ay.v

.PHONY: atari-st-diagnostic sim-fes-atari-st sim-fes-atari-st-machine sim-fes-atari-st-video
atari-st-diagnostic:
	$(PYTHON) $(ST_CORE)/diagnostic/firmware.py --out $(ST_DIAGNOSTIC)

sim-fes-atari-st: sim-fes-atari-st-ym-counter sim-fes-atari-st-ym-filter sim-fes-atari-st-ym-mixer sim-fes-atari-st-machine sim-fes-atari-st-video sim-fes-atari-st-mfp sim-fes-atari-st-mfp-bus sim-fes-atari-st-mfp-iack-timing sim-fes-atari-st-ram-bus sim-fes-atari-st-input-audio sim-fes-atari-st-io sim-fes-atari-st-psg-wait sim-fes-atari-st-floppy sim-fes-atari-st-floppy-write sim-fes-atari-st-media-port sim-fes-atari-st-media-lifecycle sim-fes-computer-interaction sim-fes-atari-st-mailbox-direct sim-fes-atari-st-memory sim-fes-atari-st-video-adapter sim-fes-atari-st-native-video sim-fes-atari-st-cache-write-coherence sim-fes-atari-st-native-border sim-fes-atari-st-shifter-output sim-fes-atari-st-short-line-video sim-fes-atari-st-media sim-fes-atari-st-media-geometry

sim-fes-atari-st-machine: atari-st-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_sim_top \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-machine" \
		$(ST_CORE)/sim/st_sim_top.sv $(ST_MACHINE_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/machine_tb.cpp" -CFLAGS '-O2'
	@cd build/sim/fes-atari-st-machine && ./Vst_sim_top "$(ST_DIAGNOSTIC)"

sim-fes-atari-st-video:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_video_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-video" \
		$(ST_CORE)/sim/st_video_sim_top.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/video_tb.cpp" -CFLAGS '-O2'
	@build/sim/fes-atari-st-video/Vst_video_sim_top

.PHONY: sim-fes-atari-st-mfp sim-fes-atari-st-input-audio sim-fes-atari-st-floppy sim-fes-atari-st-emutos
sim-fes-atari-st-mfp:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_mfp -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp" \
		$(ST_CORE)/rtl/st_mfp.sv "$(CURDIR)/$(ST_CORE)/sim/mfp_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-mfp/Vst_mfp

sim-fes-atari-st-input-audio:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-input-audio
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_input_audio_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-input-audio" \
		$(ST_CORE)/sim/st_input_audio_sim_top.sv $(ST_CORE)/rtl/st_acia.sv \
		$(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_ym2149.sv $(ST_CORE)/rtl/st_ym_filter.sv $(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv cores/fes-common/rtl/ay/zonx_ay.v \
		"$(CURDIR)/$(ST_CORE)/sim/input_audio_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-input-audio/Vst_input_audio_sim_top

sim-fes-atari-st-floppy:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-floppy
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_floppy -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-floppy" \
		$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv "$(CURDIR)/$(ST_CORE)/sim/floppy_tb.cpp" -CFLAGS '-std=c++17'
	@build/sim/fes-atari-st-floppy/Vst_floppy

.PHONY: sim-fes-atari-st-floppy-write sim-fes-computer-interaction sim-fes-atari-st-mailbox-direct sim-fes-atari-st-media-port sim-fes-atari-st-media-lifecycle
sim-fes-atari-st-floppy-write:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-floppy-write
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_floppy -Wall "-GENABLE_WRITE=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-floppy-write" \
		$(ST_CORE)/rtl/st_floppy.sv $(ST_CORE)/rtl/st_floppy_writer.sv \
		"$(CURDIR)/$(ST_CORE)/sim/floppy_write_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-floppy-write/Vst_floppy

sim-fes-computer-interaction:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module computer_interaction_sim_top -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/computer-interaction" \
		cores/fes-common/sim/computer_interaction_sim_top.sv cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		$(ST_CORE)/rtl/st_ikbd.sv $(ST_CORE)/rtl/st_acia.sv \
		"$(CURDIR)/cores/fes-common/sim/computer_interaction_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/computer-interaction/Vcomputer_interaction_sim_top

sim-fes-atari-st-mailbox-direct:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-mailbox-direct
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module mailbox_direct_compare_top -Wall -Wno-DECLFILENAME \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-mailbox-direct" \
		cores/fes-common/sim/mailbox_direct_compare_top.sv \
		cores/fes-common/rtl/fes_computer_mailbox.v cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		"$(CURDIR)/cores/fes-common/sim/mailbox_direct_compare_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mailbox-direct/Vmailbox_direct_compare_top \
		"$(CURDIR)/cores/fes-common/generated/computer-exchanges.json"

sim-fes-atari-st-media-port:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module st_media_port -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-media-port" \
		$(ST_CORE)/rtl/st_media_port.sv "$(CURDIR)/$(ST_CORE)/sim/media_port_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-port/Vst_media_port

sim-fes-atari-st-media-lifecycle:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module st_media_lifecycle_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media-lifecycle" \
		$(ST_CORE)/sim/st_media_lifecycle_sim_top.sv cores/fes-common/rtl/fes_computer_mailbox_direct.v \
		$(ST_CORE)/rtl/st_floppy_writer.sv $(ST_CORE)/rtl/st_media_writer.sv $(ST_CORE)/rtl/st_media_port.sv \
		"$(CURDIR)/$(ST_CORE)/sim/media_lifecycle_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-lifecycle/Vst_media_lifecycle_sim_top

sim-fes-atari-st-emutos:
	$(require_local_sim)
	@test -n "$(EMUTOS_ROM)" || (echo 'Set EMUTOS_ROM to a 192 KiB ST image'; exit 1)
	@mkdir -p build/sim/fes-atari-st-emutos
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_sim_top \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-emutos" \
		$(ST_CORE)/sim/st_boot_sim_top.sv $(ST_CORE)/rtl/st_system.sv \
		$(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv $(ST_IO_RTL) \
		$(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_tb.cpp" -CFLAGS '-O3 -std=c++17'
	@cd build/sim/fes-atari-st-emutos && ./Vst_boot_sim_top "$(abspath $(EMUTOS_ROM))"

.PHONY: sim-fes-atari-st-memory sim-fes-atari-st-video-adapter sim-fes-atari-st-native-video sim-fes-atari-st-native-border sim-fes-atari-st-media sim-fes-atari-st-media-geometry
.PHONY: sim-fes-atari-st-memory-slots
sim-fes-atari-st-memory-slots:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		"-GPHASE_SLOTS=1'b1" "-GPOSTED_CPU_WRITES=1'b1" "-GSINGLE_RANK_REFRESH=1'b1" "-GSLOT_REFRESH=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-slots" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_SLOT_POLICY=1'
	@build/sim/fes-atari-st-memory-slots/Vst_memory_sim_top

sim-fes-atari-st-memory: sim-fes-atari-st-memory-slots
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-memory build/sim/fes-atari-st-memory-legacy-refresh
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-memory/Vst_memory_sim_top
	@mkdir -p build/sim/fes-atari-st-memory-late-completion
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall -GEARLY_COMPLETION=0 \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-late-completion" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" -CFLAGS '-O2 -std=c++17 -DST_EARLY_COMPLETION=0'
	@build/sim/fes-atari-st-memory-late-completion/Vst_memory_sim_top
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall \
		-GEARLY_COMPLETION=0 "-GREFRESH_WAIT_CYCLES=14'd16" --Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-legacy-refresh" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_REFRESH_WAIT_CYCLES=16 -DST_EARLY_COMPLETION=0'
	@build/sim/fes-atari-st-memory-legacy-refresh/Vst_memory_sim_top
	@mkdir -p build/sim/fes-atari-st-memory-registered-input
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_memory_sim_top -Wall "-GREGISTERED_READ_INPUT=1'b1" \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-memory-registered-input" \
		$(ST_CORE)/sim/st_memory_sim_top.sv $(ST_CORE)/rtl/st_memory.sv \
		cores/fes-ramtest/rtl/sdram_addon_port.v "$(CURDIR)/$(ST_CORE)/sim/memory_tb.cpp" \
		-CFLAGS '-O2 -std=c++17 -DST_REGISTERED_READ_INPUT=1'
	@build/sim/fes-atari-st-memory-registered-input/Vst_memory_sim_top

sim-fes-atari-st-video-adapter:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_video_adapter_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-video-adapter" \
		$(ST_CORE)/sim/st_video_adapter_sim_top.sv $(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/video_adapter_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-video-adapter/Vst_video_adapter_sim_top

.PHONY: sim-fes-atari-st-native-border
sim-fes-atari-st-native-border:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-native-border"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_native_border -Wall -GEVENT_BITS=5 \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-native-border" \
		$(ST_CORE)/rtl/st_native_border.sv "$(CURDIR)/$(ST_CORE)/sim/native_border_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-native-border/Vst_native_border

.PHONY: sim-fes-atari-st-short-line-video
sim-fes-atari-st-short-line-video:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-short-line-video"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_shifter_output_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-short-line-video" \
		$(ST_CORE)/sim/st_shifter_output_sim_top.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CORE)/rtl/st_native_border.sv \
		"$(CURDIR)/$(ST_CORE)/sim/short_line_video_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-short-line-video/Vst_shifter_output_sim_top

.PHONY: sim-fes-atari-st-cache-write-coherence
sim-fes-atari-st-cache-write-coherence: sim-fes-atari-st-native-video
	@build/sim/fes-atari-st-native-video/Vst_native_video_sim_top --cache-write-coherence
	@for plane in 0 1 2 3; do \
		for phase in 221 223 225 227 229 231 233 235; do \
			build/sim/fes-atari-st-native-video/Vst_native_video_sim_top --cache-word-boundary $$plane $$phase || exit $$?; \
		done; \
	done

sim-fes-atari-st-native-video:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-native-video"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_native_video_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-native-video" \
		$(ST_CORE)/sim/st_native_video_sim_top.sv $(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/native_video_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-native-video/Vst_native_video_sim_top

sim-fes-atari-st-media:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_media_sim_top -Wall \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media" \
		$(ST_CORE)/sim/st_media_sim_top.sv $(ST_CORE)/rtl/st_media_writer.sv \
		cores/fes-common/rtl/fes_computer_mailbox_direct.v "$(CURDIR)/$(ST_CORE)/sim/media_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media/Vst_media_sim_top

sim-fes-atari-st-media-geometry:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-media-geometry
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_media_sim_top -Wall "-GGEOMETRY=1'b1" \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-media-geometry" \
		$(ST_CORE)/sim/st_media_sim_top.sv $(ST_CORE)/rtl/st_media_writer.sv \
		cores/fes-common/rtl/fes_computer_mailbox_direct.v "$(CURDIR)/$(ST_CORE)/sim/media_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-media-geometry/Vst_media_sim_top geometry

.PHONY: fetch-fes-atari-st-emutos sim-fes-atari-st-io sim-fes-atari-st-emutos-memory build-fes-atari-st
fetch-fes-atari-st-emutos:
	$(PYTHON) scripts/fetch_atari_st_emutos.py

sim-fes-atari-st-io:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) --Mdir "$(CURDIR)/build/sim/fes-atari-st-io" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/io_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-io/Vst_io_sim_top

.PHONY: sim-fes-atari-st-mfp-bus
sim-fes-atari-st-mfp-bus:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-mfp-bus
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_sim_top \
		-Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-bus" \
		$(ST_CORE)/sim/st_boot_sim_top.sv $(ST_CORE)/rtl/st_system.sv \
		$(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv $(ST_IO_RTL) \
		$(ST_CORE)/rtl/st_native_border.sv $(ST_CORE)/rtl/st_native_low_video.sv $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_bus_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@cd build/sim/fes-atari-st-mfp-bus && ./Vst_boot_sim_top
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GMFP_WAIT_STATES=4 --Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-wait" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_wait_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mfp-wait/Vst_io_sim_top

EMUTOS_SECONDS ?= 8
EMUTOS_CAPTURE ?= $(CURDIR)/build/sim/fes-atari-st-boot-memory/emutos-sdram
sim-fes-atari-st-emutos-memory:
	$(require_local_sim)
	@test -n "$(EMUTOS_ROM)" || (echo 'Set EMUTOS_ROM to a 192 KiB ST image'; exit 1)
	@mkdir -p build/sim/fes-atari-st-boot-memory
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_memory_sim_top -Wno-WIDTH \
		-GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) -Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-boot-memory" \
		$(ST_CORE)/sim/st_boot_memory_sim_top.sv $(ST_CORE)/sim/st_memory_sim_top.sv \
		$(ST_CORE)/rtl/st_system.sv $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
		$(ST_CORE)/rtl/st_memory.sv cores/fes-ramtest/rtl/sdram_addon_port.v \
		$(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) $(ST_IO_RTL) $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_memory_tb.cpp" -CFLAGS '-O3 -std=c++17'
	@cd build/sim/fes-atari-st-boot-memory && ./Vst_boot_memory_sim_top \
		"$(abspath $(EMUTOS_ROM))" "$(EMUTOS_SECONDS)" "$(abspath $(EMUTOS_CAPTURE))"

.PHONY: sim-fes-atari-st-ram-bus sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1
sim-fes-atari-st-ram-bus: sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1

sim-fes-atari-st-ram-bus-0 sim-fes-atari-st-ram-bus-1: sim-fes-atari-st-ram-bus-%:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-ram-bus-$*
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_boot_memory_sim_top -Wno-WIDTH \
		-GEARLY_COMPLETION=$* -GMFP_WAIT_STATES=$(ST_MFP_WAIT_STATES) -Icores/fes-common/generated --Mdir "$(CURDIR)/build/sim/fes-atari-st-ram-bus-$*" \
		$(ST_CORE)/sim/st_boot_memory_sim_top.sv $(ST_CORE)/sim/st_memory_sim_top.sv \
		$(ST_CORE)/rtl/st_system.sv $(ST_CORE)/rtl/st_cpu.sv $(ST_CORE)/rtl/st_machine.sv \
		$(ST_CORE)/rtl/st_memory.sv cores/fes-ramtest/rtl/sdram_addon_port.v \
		$(ST_CORE)/rtl/st_video_adapter.sv $(ST_VIDEO_RTL) $(ST_IO_RTL) $(ST_CPU_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/boot_memory_tb.cpp" -CFLAGS '-O3 -std=c++17 -DST_RAM_BUS_PROBE -DST_EARLY_COMPLETION=$*'
	@cd build/sim/fes-atari-st-ram-bus-$* && ./Vst_boot_memory_sim_top

ST_VIDEO_OUTPUT ?= direct
build-fes-atari-st:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_atari_st_oss.py --root "$(CURDIR)" \
		--video-output "$(ST_VIDEO_OUTPUT)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

.PHONY: build-fes-atari-st-card
ST_SHELL ?= build/fes-atari-st-oss
build-fes-atari-st-card:
	@test -n "$(ST_PACKAGE)" || (echo 'Set ST_PACKAGE to the exact sealed shell package'; exit 1)
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_atari_st_slot_card.py --root "$(CURDIR)" \
		--shell "$(ST_SHELL)" --package "$(ST_PACKAGE)" --slot 1 --card probe \
		$(if $(strip $(CACHE_ROOT)),--cache-root "$(CACHE_ROOT)",) $(if $(GPU_DEVICE),--gpu "$(GPU_DEVICE)",)

.PHONY: build-fes-atari-st-video-part sim-fes-atari-st-video-parts
ST_VIDEO_PART ?= direct
ST_VIDEO_PART_SEED ?= 4
build-fes-atari-st-video-part:
	@test -n "$(ST_PACKAGE)" || (echo 'Set ST_PACKAGE to the exact sealed ST shell package'; exit 1)
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_atari_st_video_part.py --shell "$(ST_SHELL)" --package "$(ST_PACKAGE)" \
		--variant "$(ST_VIDEO_PART)" --seed "$(ST_VIDEO_PART_SEED)" \
		$(if $(strip $(CACHE_ROOT)),--cache-root "$(CACHE_ROOT)",) $(if $(GPU_DEVICE),--gpu "$(GPU_DEVICE)",)

sim-fes-atari-st-video-parts:
	$(require_local_sim)
	$(PYTHON) scripts/sim_atari_st_video_parts.py

.PHONY: sim-fes-atari-st-ym-counter
sim-fes-atari-st-ym-counter:
	$(require_local_sim)
	@mkdir -p build/sim/fes-atari-st-ym-counter
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_counter_sim_top -Wall -Wno-UNUSEDSIGNAL \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-counter" \
		$(ST_CORE)/sim/st_ym_counter_sim_top.sv cores/fes-common/rtl/ay/zonx_ay.v \
		"$(CURDIR)/$(ST_CORE)/sim/ym_counter_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-ym-counter/Vst_ym_counter_sim_top

.PHONY: sim-fes-atari-st-ym-mixer
sim-fes-atari-st-ym-mixer:
	$(require_local_sim)
	$(PYTHON) scripts/generate_st_ym_mix_rom.py --check
	@mkdir -p build/sim/fes-atari-st-ym-mixer
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_mixer -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-mixer" \
		$(ST_CORE)/rtl/st_ym_mixer.sv $(ST_CORE)/rtl/st_ym_mix_rom.sv \
		"$(CURDIR)/$(ST_CORE)/sim/ym_mixer_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-ym-mixer/Vst_ym_mixer

.PHONY: sim-fes-atari-st-ym-filter
sim-fes-atari-st-ym-filter:
	$(require_local_sim)
	@set -e; for profile in scaled nominal; do \
		if [ "$$profile" = scaled ]; then chip=500000; fabric=8000000; else chip=2005311; fabric=52224000; fi; \
		mkdir -p build/sim/fes-atari-st-ym-filter-$$profile; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_ym_filter -Wall \
			-GCHIP_CLOCK_HZ=$$chip --Mdir "$(CURDIR)/build/sim/fes-atari-st-ym-filter-$$profile" \
			$(ST_CORE)/rtl/st_ym_filter.sv "$(CURDIR)/$(ST_CORE)/sim/ym_filter_tb.cpp" \
			-CFLAGS "-O2 -std=c++17 -DST_YM_FILTER_TEST_CHIP_HZ=$$chip -DST_YM_FILTER_TEST_SYS_HZ=$$fabric"; \
		build/sim/fes-atari-st-ym-filter-$$profile/Vst_ym_filter; \
	done

.PHONY: sim-fes-atari-st-shifter-output
sim-fes-atari-st-shifter-output:
	$(require_local_sim)
	@mkdir -p "$(CURDIR)/build/sim/fes-atari-st-shifter-output"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_shifter_output_sim_top -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-shifter-output" \
		$(ST_CORE)/sim/st_shifter_output_sim_top.sv $(ST_CORE)/rtl/st_native_low_video.sv \
		$(ST_CORE)/rtl/st_native_border.sv "$(CURDIR)/$(ST_CORE)/sim/shifter_output_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-shifter-output/Vst_shifter_output_sim_top

.PHONY: sim-fes-atari-st-psg-wait
sim-fes-atari-st-psg-wait:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_io_sim_top -Wall \
		-GPSG_WAIT_STATES=4 --Mdir "$(CURDIR)/build/sim/fes-atari-st-psg-wait" \
		$(ST_CORE)/sim/st_io_sim_top.sv $(ST_IO_RTL) \
		"$(CURDIR)/$(ST_CORE)/sim/psg_wait_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-psg-wait/Vst_io_sim_top

.PHONY: sim-fes-atari-st-mfp-iack-timing
sim-fes-atari-st-mfp-iack-timing:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module st_mfp_iack_timing \
		--Mdir "$(CURDIR)/build/sim/fes-atari-st-mfp-iack-timing" \
		$(ST_CORE)/rtl/st_system.sv \
		"$(CURDIR)/$(ST_CORE)/sim/mfp_iack_timing_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-atari-st-mfp-iack-timing/Vst_mfp_iack_timing

.PHONY: toolchain-fes-atari-st
toolchain-fes-atari-st:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-atari-st/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-atari-st") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

# PR-tier smoke simulation (fes/core.toml).
.PHONY: sim-fes-atari-st-smoke
sim-fes-atari-st-smoke: sim-fes-atari-st-machine
