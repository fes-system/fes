# The ZX Spectrum family's make targets (ADR 0013): simulations, diagnostics,
# OSS builds and its HIP toolchain. The misteross Makefile includes this file
# where the Spectrum section used to be; a family repository carries it as
# fes/core.mk.

SPECTRUM_DIAGNOSTIC := build/diagnostics/fes-spectrum
SPECTRUM_VERILATOR_FLAGS := -Wall -Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHEXPAND \
	-Wno-WIDTHTRUNC -Wno-CASEX -Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM \
	-Wno-CASEINCOMPLETE -Wno-CASEOVERLAP -Wno-SYNCASYNCNET -Wno-UNOPTFLAT \
	-Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
	-Icores/fes-spectrum/rtl -Icores/fes-common/generated -Icores/fes-common/rtl
SPECTRUM_RTL := cores/fes-spectrum/rtl/spectrum_machine.sv cores/fes-spectrum/rtl/spectrum_ula.sv \
	cores/fes-spectrum/rtl/spectrum_contention.sv cores/fes-spectrum/rtl/spectrum_ram.v \
	cores/fes-spectrum/rtl/spectrum_rom.v cores/fes-spectrum/rtl/spectrum_video.v \
	cores/fes-spectrum/rtl/spectrum_tape.v cores/fes-spectrum/rtl/spectrum_snapshot.v \
	cores/fes-spectrum/rtl/spectrum_beta.sv cores/fes-spectrum/rtl/spectrum_fdd.sv \
	cores/fes-spectrum/rtl/spectrum_upd765.sv \
	cores/fes-spectrum/rtl/spectrum_keyboard.v \
	cores/fes-spectrum/rtl/spectrum_audio.v cores/fes-spectrum/rtl/spectrum_slot_sockets.v \
	cores/fes-common/rtl/ay/zonx_ay.v $(FES_Z80_NMOS_RTL)
SPECTRUM_PLANE_RTL := cores/fes-common/rtl/fes_display_cdc.v cores/fes-common/rtl/fes_display_plane.v \
	cores/fes-menu/rtl/fes_menu_control.v cores/fes-menu/rtl/fes_menu_video.v \
	cores/fes-menu/rtl/fes_menu_reader.v cores/fes-common/rtl/fes_hps_ddr.v \
	cores/fes-common/rtl/fes_hps_ddr_guard.v cores/fes-common/rtl/fes_media_ddr.v \
	cores/fes-common/sim/hps_ddr_media_model.v

.PHONY: spectrum-diagnostic sim-fes-spectrum sim-fes-spectrum-machine sim-fes-spectrum-board sim-fes-spectrum-tape
.PHONY: sim-fes-spectrum-contention sim-fes-spectrum-rom sim-fes-spectrum-keyboard
spectrum-diagnostic:
	@mkdir -p $(SPECTRUM_DIAGNOSTIC)
	$(PYTHON) cores/fes-spectrum/diagnostic/firmware.py --output-dir $(SPECTRUM_DIAGNOSTIC)

sim-fes-spectrum: sim-fes-spectrum-machine sim-fes-spectrum-board sim-fes-spectrum-tape sim-fes-spectrum-keyboard

# HID keys, Shift and the punctuation keys' SYMBOL SHIFT chords to the matrix.
sim-fes-spectrum-keyboard:
	$(require_local_sim)
	@mkdir -p build/sim/fes-spectrum-keyboard
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module spectrum_keyboard $(SPECTRUM_VERILATOR_FLAGS) \
		-GSTABLE_CYCLES=20 --Mdir "$(CURDIR)/build/sim/fes-spectrum-keyboard" \
		cores/fes-spectrum/rtl/spectrum_keyboard.v "$(CURDIR)/cores/fes-spectrum/sim/keyboard_tb.cpp"
	@build/sim/fes-spectrum-keyboard/Vspectrum_keyboard

sim-fes-spectrum-rom:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_spectrum_rom.py --verilator "$(VERILATOR)" --mem-sim "$(ROM_MEM_SIM)"

# Every model's machine with the open diagnostic firmware.
sim-fes-spectrum-machine:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_spectrum.py --verilator "$(VERILATOR)"

# Fuse's per-instruction contention points; fetches the pinned fixtures.
sim-fes-spectrum-contention:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_spectrum.py --verilator "$(VERILATOR)" --model 48 --download

# The PZX deck against a reference expansion; the 48K build also stops at
# STOP blocks flagged 48K-only.
sim-fes-spectrum-tape:
	$(require_local_sim)
	@mkdir -p build/sim/fes-spectrum-tape build/sim/fes-spectrum-tape-48k
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module spectrum_tape -Wall \
		--Mdir "$(CURDIR)/build/sim/fes-spectrum-tape" \
		cores/fes-spectrum/rtl/spectrum_tape.v \
		"$(CURDIR)/cores/fes-spectrum/sim/tape_tb.cpp"
	@build/sim/fes-spectrum-tape/Vspectrum_tape
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module spectrum_tape -Wall -GIS_48K=1\'b1 \
		-CFLAGS -DTAPE_IS_48K=1 --Mdir "$(CURDIR)/build/sim/fes-spectrum-tape-48k" \
		cores/fes-spectrum/rtl/spectrum_tape.v \
		"$(CURDIR)/cores/fes-spectrum/sim/tape_tb.cpp"
	@build/sim/fes-spectrum-tape-48k/Vspectrum_tape

sim-fes-spectrum-board: spectrum-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-spectrum-board
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module top $(SPECTRUM_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-spectrum-board" \
		cores/fes-spectrum/sim/board_models.v cores/fes-spectrum/rtl/top.v $(SPECTRUM_RTL) \
		$(SPECTRUM_PLANE_RTL) cores/fes-common/rtl/fes_computer_mailbox.v \
		cores/fes-common/rtl/fes_audio_output.v cores/fes-common/rtl/fes_audio_i2s.v \
		"$(CURDIR)/cores/fes-spectrum/sim/board_tb.cpp"
	@build/sim/fes-spectrum-board/Vtop

.PHONY: build-fes-spectrum build-fes-spectrum128 build-fes-spectrum-plus3 build-fes-pentagon
build-fes-spectrum:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_spectrum_oss.py --root "$(CURDIR)" --model 48$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-spectrum128:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_spectrum_oss.py --root "$(CURDIR)" --model 128$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-spectrum-plus3:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_spectrum_oss.py --root "$(CURDIR)" --model plus3$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-pentagon:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_spectrum_oss.py --root "$(CURDIR)" --model pentagon$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

toolchain-fes-spectrum:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-spectrum/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-spectrum") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: sim-fes-spectrum-smoke
sim-fes-spectrum-smoke: sim-fes-spectrum-keyboard
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_spectrum.py --verilator "$(VERILATOR)" --model 48 --smoke
