# The ZX81 family's make targets (ADR 0013): simulations, diagnostics, open
# ROMs, package builds and its HIP toolchain. The misteross Makefile includes
# this file; a family repository carries it as fes/core.mk.

.PHONY: sim-fes-zx81-bus sim-fes-zx81-expansion
sim-fes-zx81-bus:
	$(require_local_sim)
	@for cart in ram16k zonx qs_chrs; do \
		name=$$cart; if [ $$cart = qs_chrs ]; then name=qs; fi; \
		mkdir -p build/sim/fes-zx81-bus-$$name; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module expansion_bus_harness -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND \
		-Wno-PINCONNECTEMPTY -Wno-DECLFILENAME -Wno-UNUSEDPARAM \
		$(VERILATOR_SIMILARNAME) \
		-Icores/fes-zx81/rtl -Icores/fes-zx81/expansions \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-bus-$$name" \
		cores/fes-zx81/sim/expansion_bus_harness.v \
		cores/fes-zx81/expansions/$$cart.v cores/fes-common/rtl/ay/zonx_ay.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_expansion_socket.v cores/fes-zx81/rtl/zx81_dpram.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/bus_tb.cpp" || exit $$?; \
		build/sim/fes-zx81-bus-$$name/Vexpansion_bus_harness $$name || exit $$?; \
	done

# These benches boot ZX81 BASIC from the user-supplied edition 3 ROM. No ROM
# bytes are committed; set FES_ZX81_ROM to the 8 KiB image, or the targets skip.
.PHONY: zx81-rom-hex sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save
ZX81_ROM_HEX := $(CURDIR)/build/sim/zx81-rom/zx81.hex
sim-fes-zx81-expansion: sim-fes-zx81-bus
ifneq ($(strip $(FES_ZX81_ROM)),)
zx81-rom-hex:
	$(PYTHON) scripts/zx81_rom.py --rom "$(FES_ZX81_ROM)" --hex "$(ZX81_ROM_HEX)"

sim-fes-zx81-expansion: zx81-rom-hex
	$(require_local_sim)
	@for cart in 0 1; do \
		mkdir -p build/sim/fes-zx81-expansion-$$cart; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module expansion_machine -Wall \
		-GCART_PRESENT=$$cart -GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_SIMILARNAME) $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/rtl -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-expansion-$$cart" \
		cores/fes-zx81/sim/expansion_machine.v \
		cores/fes-zx81/expansions/ram16k.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v cores/fes-zx81/rtl/zx81_expansion_socket.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/expansion_tb.cpp" || exit $$?; \
		if [ $$cart = 0 ]; then ramtop=0x4400; else ramtop=0x8000; fi; \
		build/sim/fes-zx81-expansion-$$cart/Vexpansion_machine $$ramtop || exit $$?; \
	done

sim-fes-zx81-rom: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-rom
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module rom_init_window -Wall \
		-GROM_INIT='"$(ZX81_ROM_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-PINCONNECTEMPTY \
		-Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-rom" \
		cores/fes-zx81/sim/rom_init_window.v \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/rom_init_tb.cpp"
	@build/sim/fes-zx81-rom/Vrom_init_window "$(ZX81_ROM_HEX)"

sim-fes-zx81-machine: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-machine" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/machine_tb.cpp"
	@build/sim/fes-zx81-machine/Vzx81_machine

sim-fes-zx81-save: zx81-rom-hex
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-save
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_ROM_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-save" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/save_tb.cpp"
	@build/sim/fes-zx81-save/Vzx81_machine
else
sim-fes-zx81-expansion sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-save:
	@echo "SKIP $@: set FES_ZX81_ROM to the ZX81 edition 3 BASIC ROM"
endif

# The open diagnostic firmware (cores/fes-zx81/diagnostic/firmware.py) needs
# no ROM. It runs through the ROM port, the machine with LOAD and SAVE, and
# the expansion edge with the vacant 1 KiB and the 16 KiB pack.
ZX81_DIAGNOSTIC := build/diagnostics/fes-zx81
ZX81_DIAGNOSTIC_HEX := $(CURDIR)/$(ZX81_DIAGNOSTIC)/firmware.hex
.PHONY: zx81-diagnostic sim-fes-zx81-diagnostic
zx81-diagnostic:
	$(PYTHON) cores/fes-zx81/diagnostic/firmware.py --output-dir $(ZX81_DIAGNOSTIC)

sim-fes-zx81-diagnostic: zx81-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-diagnostic-rom build/sim/fes-zx81-diagnostic
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module rom_init_window -Wall \
		-GROM_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		-Wno-UNUSEDSIGNAL -Wno-PINCONNECTEMPTY \
		-Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic-rom" \
		cores/fes-zx81/sim/rom_init_window.v \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/rom_init_tb.cpp"
	@build/sim/fes-zx81-diagnostic-rom/Vrom_init_window "$(ZX81_DIAGNOSTIC_HEX)"
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GFIRMWARE_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/diagnostic_tb.cpp"
	@build/sim/fes-zx81-diagnostic/Vzx81_machine "$(ZX81_DIAGNOSTIC_HEX)" 0x8000
	@for cart in 0 1; do \
		mkdir -p build/sim/fes-zx81-diagnostic-expansion-$$cart; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module expansion_machine -Wall \
		-GCART_PRESENT=$$cart -GFIRMWARE_INIT='"$(ZX81_DIAGNOSTIC_HEX)"' \
		-CFLAGS -DDIAGNOSTIC_EXPANSION \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_SIMILARNAME) $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/rtl -Icores/fes-common/rtl/z80 \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-diagnostic-expansion-$$cart" \
		cores/fes-zx81/sim/expansion_machine.v \
		cores/fes-zx81/expansions/ram16k.v \
		experiments/901_plugged_base/sim/mistral_ff_model.v \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v cores/fes-zx81/rtl/zx81_expansion_socket.v \
		cores/fes-zx81/rtl/zx81_ram_pack.v \
		"$(CURDIR)/cores/fes-zx81/sim/diagnostic_tb.cpp" || exit $$?; \
		if [ $$cart = 0 ]; then ramtop=0x4400; else ramtop=0x8000; fi; \
		build/sim/fes-zx81-diagnostic-expansion-$$cart/Vexpansion_machine "$(ZX81_DIAGNOSTIC_HEX)" $$ramtop || exit $$?; \
	done

.PHONY: sim-fes-zx81-variants
sim-fes-zx81-variants:
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-variants
	@# The same probe for both ROMs: the ZX81's at 0, the ZX80's 4 KiB at 8192.
	@{ cat cores/fes-zx81/sim/variant_probe.hex; echo '@2000'; \
		sed -n 1,4096p cores/fes-zx81/sim/variant_probe.hex; } > build/sim/fes-zx81-variants/probe.hex
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GEXTERNAL_RAM=1 \
		-GFIRMWARE_INIT='"$(CURDIR)/build/sim/fes-zx81-variants/probe.hex"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-variants" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/variant_tb.cpp"
	@for model in zx81 zx80 ts1000 ts1500; do \
		build/sim/fes-zx81-variants/Vzx81_machine $$model || exit $$?; \
	done
	@mkdir -p build/sim/fes-zx81-variant-zx80-load
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		-GEXTERNAL_RAM=1 \
		-GFIRMWARE_INIT='"$(CURDIR)/cores/fes-zx81/sim/zx80_load_probe.hex"' \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-variant-zx80-load" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/tape_load_tb.cpp"
	@build/sim/fes-zx81-variant-zx80-load/Vzx81_machine

.PHONY: zx81-openrom sim-fes-zx81-openrom
zx81-openrom:
	@$(PYTHON) scripts/build_zx81_openrom.py

# The open ROM on the real machine RTL. One build, three machines:
# 1k, the stock ZX81; 16k, with 16 KiB; ts1000, the 2 KiB NTSC TS1000. Each
# runs the full check. Tapes made by other tools (the FogCast starter shelf,
# when this checkout has it) then load on 1 KiB and 16 KiB.
ZX81_TAPES ?= $(CURDIR)/../FogCast/internal/zx81tapes/assets
# Keep objects built with the former size policy out of the speed build.
ZX81_OPENROM_SIM_DIR := build/sim/fes-zx81-openrom-cxx-o3
sim-fes-zx81-openrom: zx81-openrom
	$(require_local_sim)
	@mkdir -p $(ZX81_OPENROM_SIM_DIR)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O3 -MAKEFLAGS 'OPT_FAST=-O3 OPT_GLOBAL=-O3' --top-module zx81_machine -Wall \
		-Wno-UNUSEDSIGNAL -Wno-UNOPTFLAT -Wno-CASEINCOMPLETE -Wno-WIDTHTRUNC \
		-Wno-WIDTHEXPAND -Wno-SYNCASYNCNET -Wno-PINCONNECTEMPTY \
		-Wno-DECLFILENAME -Wno-IMPLICITSTATIC -Wno-VARHIDDEN -Wno-UNUSEDPARAM \
		-Wno-CASEX -Wno-BLKSEQ $(VERILATOR_PROCASSINIT) \
		-GEXTERNAL_RAM=1 '-GFIRMWARE_INIT="$(CURDIR)/build/zx81-openrom/zx81-openrom.hex"' \
		-Icores/fes-zx81/generated -Icores/fes-common/rtl/z80 -Icores/fes-zx81/rtl \
		--Mdir "$(CURDIR)/$(ZX81_OPENROM_SIM_DIR)" \
		cores/fes-zx81/rtl/zx81_machine_clock.v cores/fes-zx81/rtl/zx81_machine.sv \
		$(FES_Z80_NMOS_RTL) \
		cores/fes-zx81/rtl/zx81_dpram.v \
		"$(CURDIR)/cores/fes-zx81/sim/openrom_tb.cpp"
	@for machine in 1k 16k ts1000; do \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine $$machine new-boundary "$(CURDIR)/build/zx81-openrom/zx81-openrom.sym" || exit 1; \
	done
	@for machine in 1k ts1000; do \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine $$machine sysvar-code || exit 1; \
	done
	@$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 1k check & one=$$!; \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine ts1000 check & ntsc=$$!; \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 16k check; sixteen=$$?; \
		wait $$one; one=$$?; wait $$ntsc; ntsc=$$?; \
		test $$one = 0 && test $$ntsc = 0 && test $$sixteen = 0
	@if [ -f "$(ZX81_TAPES)/guess-number.p" ]; then \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 1k load "$(ZX81_TAPES)/guess-number.p" && \
		$(ZX81_OPENROM_SIM_DIR)/Vzx81_machine 16k load "$(ZX81_TAPES)/aritm.p"; \
	else echo "SKIP tape loads: no FogCast starter tapes at $(ZX81_TAPES)"; fi

.PHONY: zx80-openrom sim-fes-zx80-openrom
zx80-openrom:
	@python3 scripts/build_zx81_openrom.py --model zx80

# The open ZX80 ROM on the ZX80 machine RTL (16 KiB): each script recorded
# with Sinclair's ROM (openrom-zx80/dev/ref) must leave the same program,
# variables, edit line and screen. The checked-in prog3.o LOAD fixture also
# exercises the machine's $0207 trap and is compared against regress.expected.
sim-fes-zx80-openrom: zx80-openrom
	$(require_local_sim)
	@VERILATOR="$(VERILATOR)" cores/fes-zx81/openrom-zx80/dev/build_probe.sh "$(CURDIR)/build/zx80-openrom/zx80-openrom.hex" \
		"$(CURDIR)/build/sim/fes-zx80-openrom" >/dev/null
	@python3 cores/fes-zx81/openrom-zx80/dev/rtl_compare.py build/sim/fes-zx80-openrom/Vzx81_machine

# The open ROM checks take two hours: they run when a ZX81 change lands on main
# (scripts/long_simulations.py), not here.
sim-fes-zx81: sim-fes-machine-model sim-fes-zx81-diagnostic sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-expansion sim-fes-display-plane sim-fes-zx81-session sim-fes-zx81-variants sim-fes-zx81-save
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_video_720p -Wall \
		-Wno-UNUSEDSIGNAL -Wno-WIDTHTRUNC -Wno-WIDTHEXPAND -Wno-UNUSEDPARAM \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-video" \
		cores/fes-zx81/rtl/zx81_video_720p.v \
		"$(CURDIR)/cores/fes-zx81/sim/video_tb.cpp"
	@build/sim/fes-zx81-video/Vzx81_video_720p

.PHONY: sim-fes-zx81-session
sim-fes-zx81-session:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_zx81_session.py --verilator "$(VERILATOR)"

build-fes-zx81-quartus:
	$(PYTHON) scripts/build_fes_zx81_quartus.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

build-fes-zx81:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_zx81_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)$(if $(filter 1,$(BEST_FMAX)), --best-fmax$(if $(strip $(GPU_DEVICES)), --gpu-devices "$(GPU_DEVICES)",),)

toolchain-fes-zx81: toolchain-zx81-expansion

.PHONY: toolchain-zx81-expansion
toolchain-zx81-expansion:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-zx81/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/zx81-expansion") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: sim-fes-zx81-clock sim-fes-zx81-ay
sim-fes-zx81-clock:
	$(require_local_sim)
	@mkdir -p build/sim/fes-zx81-clock
	@$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build --top-module zx81_machine_clock -Wall -Wno-UNUSEDSIGNAL \
		--Mdir "$(CURDIR)/build/sim/fes-zx81-clock" \
		cores/fes-zx81/rtl/zx81_machine_clock.v "$(CURDIR)/cores/fes-zx81/sim/clock_tb.cpp"
	@build/sim/fes-zx81-clock/Vzx81_machine_clock
sim-fes-zx81-ay:
	@python3 -m unittest tests.test_zonx_ay tests.test_zx81_zonx_firmware -v

# The PR-tier smoke run (fes/core.toml): boot and a few frames.
.PHONY: sim-fes-zx81-smoke
# The ZX81 diagnostic needs no ROM; the BASIC benches run when FES_ZX81_ROM is set.
sim-fes-zx81-smoke: sim-fes-machine-model sim-fes-zx81-diagnostic sim-fes-zx81-rom sim-fes-zx81-machine sim-fes-zx81-variants
