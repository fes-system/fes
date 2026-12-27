# The Commodore 64 family's make targets (ADR 0013): simulations, diagnostics,
# OSS builds and its HIP toolchain. The misteross Makefile includes this file
# where the C64 section used to be; a family repository carries it as
# fes/core.mk.

C64_SID_AUDIO_SOURCES := cores/fes-c64/rtl/c64_sid_8580_lookup.sv cores/fes-c64/rtl/c64_sid_8580_audio.sv cores/fes-c64/rtl/c64_sid_svf.sv cores/fes-c64/rtl/c64_sid_filter_rom.sv cores/fes-c64/rtl/c64_sid_filter_table.sv cores/fes-c64/rtl/c64_sid_vcr_shared.sv cores/fes-c64/rtl/c64_sid_integrator.sv cores/fes-c64/rtl/c64_sid_filter.sv cores/fes-c64/rtl/c64_sid_output_filter.sv cores/fes-c64/rtl/c64_sid_dac.sv cores/fes-c64/rtl/c64_sid_audio.sv
C64_DIAGNOSTIC := build/diagnostics/fes-c64
C64_VERILATOR_FLAGS := -DFES_SIMULATION -Wall -Wno-UNUSEDSIGNAL -Wno-DECLFILENAME -Wno-WIDTHEXPAND \
	-Wno-WIDTHTRUNC -Wno-CASEX -Wno-PINCONNECTEMPTY -Wno-UNUSEDPARAM \
	-Wno-CASEINCOMPLETE -Wno-CASEOVERLAP -Wno-SYNCASYNCNET -Wno-UNOPTFLAT \
	$(VERILATOR_PROCASSINIT) \
	-Icores/fes-c64/rtl -Icores/fes-c64/expansions -Icores/fes-common/generated
# Full writable visibility remains available for deep internal diagnostics.
C64_BOOT_FULL_VISIBILITY ?= 0
C64_BOOT_VISIBILITY := $(if $(filter 1,$(C64_BOOT_FULL_VISIBILITY)),--public-flat-rw,cores/fes-c64/sim/observe.vlt)
C64_RTL := cores/fes-c64/rtl/c64_machine.sv cores/fes-c64/rtl/c64_ram.v \
	cores/fes-c64/rtl/c64_color_ram.v \
	cores/fes-c64/rtl/c64_rom.v cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv \
	cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv cores/fes-c64/rtl/c64_frame_store.sv cores/fes-c64/rtl/c64_sid_envelope.sv cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid.v $(C64_SID_AUDIO_SOURCES) \
	cores/fes-c64/rtl/c64_cia.v cores/fes-c64/rtl/c64_disk_store.v \
	cores/fes-c64/rtl/c64_drive1541.sv cores/fes-c64/rtl/c64_via.v cores/fes-c64/rtl/c64_gcr_read.v \
	cores/fes-c64/rtl/c64_gcr_write.sv cores/fes-c64/rtl/c64_tape.sv cores/fes-c64/rtl/c64_d64_medium.sv \
	cores/fes-c64/rtl/c64_keyboard.v cores/fes-c64/rtl/c64_slot_sockets.v \
	cores/fes-c64/expansions/probe.v \
	cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v

.PHONY: c64-diagnostic sim-fes-c64 sim-fes-c64-cia sim-fes-c64-cia-reference sim-fes-c64-color-ram
c64-diagnostic:
	@mkdir -p $(C64_DIAGNOSTIC)
	$(PYTHON) cores/fes-c64/diagnostic/firmware.py --output-dir $(C64_DIAGNOSTIC)
	$(PYTHON) cores/fes-c64/diagnostic/disk.py --output $(C64_DIAGNOSTIC)/disk.d64 \
		--hex-output $(C64_DIAGNOSTIC)/disk.hex

sim-fes-c64-cia:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-cia
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_cia $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-cia" \
		cores/fes-c64/rtl/c64_cia.v "$(CURDIR)/cores/fes-c64/sim/cia_tb.cpp"
	@build/sim/fes-c64-cia/Vc64_cia

sim-fes-c64-cia-reference:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-cia-reference
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_cia $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-cia-reference" \
		cores/fes-c64/rtl/c64_cia.v "$(CURDIR)/cores/fes-c64/sim/cia_timing_tb.cpp"
	@build/sim/fes-c64-cia-reference/Vc64_cia

.PHONY: sim-fes-c64-d021
sim-fes-c64-d021:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-d021
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module d021_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-d021" \
		cores/fes-c64/sim/d021_sim_top.sv $(C64_RTL) "$(CURDIR)/cores/fes-c64/sim/d021_tb.cpp" \
		-CFLAGS '-O2 -std=c++17' -MAKEFLAGS 'OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3'
	@for fixture in 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23; do \
		build/sim/fes-c64-d021/Vd021_sim_top $$fixture \
		build/sim/fes-c64-d021/firmware.hex build/sim/fes-c64-d021/disk.hex || exit $$?; \
	done

C64_VIC_TIMING_RTL := cores/fes-c64/rtl/c64_vic.v \
		cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv \
		cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv \
		cores/fes-c64/rtl/c64_vic_sprite_fetch.sv cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_color_ram.v

.PHONY: sim-fes-c64-vic-timing
sim-fes-c64-vic-timing:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-vic-timing
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module vic_timing_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-vic-timing" \
		cores/fes-c64/sim/vic_timing_sim_top.sv $(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/vic_timing_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-vic-timing/Vvic_timing_sim_top

.PHONY: sim-fes-c64-ntsc-display
sim-fes-c64-ntsc-display:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-ntsc-display
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-ntsc-display" \
		$(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/ntsc_display_tb.cpp"
	@build/sim/fes-c64-ntsc-display/Vc64_vic

.PHONY: sim-fes-c64-paln-display
sim-fes-c64-paln-display:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-paln-display
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-paln-display" \
		$(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/paln_display_tb.cpp"
	@build/sim/fes-c64-paln-display/Vc64_vic

.PHONY: sim-fes-c64-ntsc-timing
sim-fes-c64-ntsc-timing:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-ntsc-timing
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module ntsc_timing_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-ntsc-timing" \
		cores/fes-c64/sim/ntsc_timing_sim_top.sv $(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/ntsc_timing_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-ntsc-timing/Vntsc_timing_sim_top

.PHONY: sim-fes-c64-paln-timing
sim-fes-c64-paln-timing:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-paln-timing
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module paln_timing_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-paln-timing" \
		cores/fes-c64/sim/paln_timing_sim_top.sv $(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/paln_timing_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-paln-timing/Vpaln_timing_sim_top

.PHONY: sim-fes-c64-early-ntsc-timing
sim-fes-c64-early-ntsc-timing:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-early-ntsc-timing
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module early_ntsc_timing_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-early-ntsc-timing" \
		cores/fes-c64/sim/early_ntsc_timing_sim_top.sv $(C64_VIC_TIMING_RTL) "$(CURDIR)/cores/fes-c64/sim/early_ntsc_timing_tb.cpp" \
		-CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-early-ntsc-timing/Vearly_ntsc_timing_sim_top

.PHONY: sim-fes-c64-vic
.PHONY: sim-fes-c64-so sim-fes-c64-drive-so sim-fes-c64-via sim-fes-c64-drive sim-fes-c64-drive-build
sim-fes-c64-drive-so:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-drive-so
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module drive_so_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-drive-so" \
		cores/fes-c64/sim/drive_so_sim_top.sv cores/fes-c64/rtl/c64_drive1541.sv \
		cores/fes-c64/rtl/c64_via.v cores/fes-common/rtl/cpu6502/cpu6502.v \
		cores/fes-common/rtl/cpu6502/cpu6502_alu.v "$(CURDIR)/cores/fes-c64/sim/drive_so_tb.cpp"
	@build/sim/fes-c64-drive-so/Vdrive_so_sim_top

sim-fes-c64-so:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-so build/sim/fes-c64-so-disabled
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) --public-flat-rw -GENABLE_SO=1 \
		--Mdir "$(CURDIR)/build/sim/fes-c64-so" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/so_tb.cpp"
	@build/sim/fes-c64-so/Vcpu6502
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-so-disabled" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/so_tb.cpp"
	@build/sim/fes-c64-so-disabled/Vcpu6502 +SO_DISABLED=1

sim-fes-c64-via:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-via
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_via $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-via" \
		cores/fes-c64/rtl/c64_via.v "$(CURDIR)/cores/fes-c64/sim/via_tb.cpp"
	@build/sim/fes-c64-via/Vc64_via

sim-fes-c64-drive-build:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-drive
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_drive_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-drive" \
		cores/fes-c64/sim/c64_drive_sim_top.sv cores/fes-c64/rtl/c64_rom.v \
		cores/fes-c64/rtl/c64_drive1541.sv cores/fes-c64/rtl/c64_via.v \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/drive_tb.cpp"

sim-fes-c64-drive: sim-fes-c64-so sim-fes-c64-drive-so sim-fes-c64-via sim-fes-c64-drive-build
	$(PYTHON) cores/fes-c64/diagnostic/drive_firmware.py --output-dir build/diagnostics/fes-c64-drive
	@cd build/sim/fes-c64-drive && ./Vc64_drive_sim_top \
		+C64_FIRMWARE_HEX=$(CURDIR)/build/diagnostics/fes-c64-drive/combined-firmware.hex \
		+C64_DRIVE_DIAGNOSTIC=1 +C64_DRIVE_CYCLES=1000000

sim-fes-c64-vic:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-vic
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-vic" \
		cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv cores/fes-c64/rtl/c64_frame_store.sv cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/vic_tb.cpp"
	@build/sim/fes-c64-vic/Vc64_vic

.PHONY: sim-fes-c64-keyboard
sim-fes-c64-keyboard:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-keyboard
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_keyboard $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-keyboard" \
		cores/fes-c64/rtl/c64_keyboard.v "$(CURDIR)/cores/fes-c64/sim/keyboard_tb.cpp"
	@build/sim/fes-c64-keyboard/Vc64_keyboard

sim-fes-c64-color-ram:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-color-ram
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_color_ram $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-color-ram" \
		cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/color_ram_tb.cpp"
	@build/sim/fes-c64-color-ram/Vc64_color_ram

.PHONY: c64-openrom sim-fes-c64-openrom sim-fes-c64-openrom-ntsc
c64-openrom:
	@$(PYTHON) scripts/build_c64_openrom.py

sim-fes-c64-openrom: sim-fes-c64-boot-build
	@$(PYTHON) scripts/sim_c64_openrom.py

sim-fes-c64-openrom-ntsc: sim-fes-c64-boot-ntsc-build
	@$(PYTHON) scripts/sim_c64_openrom.py --ntsc

.PHONY: sim-fes-c64-openrom-media sim-fes-c64-openrom-media-ntsc
sim-fes-c64-openrom-media: sim-fes-c64-boot-build
	@$(PYTHON) scripts/sim_c64_writable_media.py

sim-fes-c64-openrom-media-ntsc: sim-fes-c64-boot-ntsc-build
	@$(PYTHON) scripts/sim_c64_writable_media.py --ntsc

C64_BOOT_SIM_NAME = $(patsubst sim-%-build,%,$@)
C64_BOOT_TARGETS := sim-fes-c64-boot-build sim-fes-c64-boot-ntsc-build \
                    sim-fes-c64-boot-oracle-build sim-fes-c64-boot-oracle-ntsc-build
C64_BOOT_TARGETS += $(C64_BOOT_TARGETS:-build=-8580-build)
.PHONY: $(C64_BOOT_TARGETS) sim-fes-c64-gcr
$(C64_BOOT_TARGETS):
	$(require_local_sim)
	@mkdir -p build/sim/$(C64_BOOT_SIM_NAME)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_boot_sim_top $(C64_VERILATOR_FLAGS) $(C64_BOOT_VISIBILITY) --savable \
		$(if $(findstring -ntsc-,$@),-GREGION=1) $(if $(findstring -8580-,$@),-GSID_8580=1) \
		$(if $(findstring -oracle-,$@),-DFES_C64_EXTERNAL_MEDIUM_SIM -CFLAGS -DFES_C64_EXTERNAL_MEDIUM_SIM) \
		-MAKEFLAGS 'OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3' \
		--Mdir "$(CURDIR)/build/sim/$(C64_BOOT_SIM_NAME)" \
		cores/fes-c64/sim/c64_boot_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/boot_tb.cpp"

.PHONY: sim-fes-c64-write sim-fes-c64-tape
sim-fes-c64-write:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-write
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_gcr_write $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-write" cores/fes-c64/rtl/c64_gcr_write.sv \
		"$(CURDIR)/cores/fes-c64/sim/gcr_write_tb.cpp"
	@build/sim/fes-c64-write/Vc64_gcr_write

sim-fes-c64-tape:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-tape
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_tape $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-tape" cores/fes-c64/rtl/c64_tape.sv \
		"$(CURDIR)/cores/fes-c64/sim/tape_tb.cpp"
	@build/sim/fes-c64-tape/Vc64_tape

C64_MEDIUM_FIXTURE := build/sim/fes-c64-medium-fixture
.PHONY: c64-medium-fixture sim-fes-c64-medium sim-fes-c64-medium-mailbox
c64-medium-fixture:
	$(PYTHON) cores/fes-c64/sim/medium_fixture.py --output-dir $(C64_MEDIUM_FIXTURE)

sim-fes-c64-medium: c64-medium-fixture
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-medium
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module medium_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-medium" \
		cores/fes-c64/sim/medium_top.sv cores/fes-c64/rtl/c64_d64_medium.sv \
		cores/fes-c64/rtl/c64_disk_store.v "$(CURDIR)/cores/fes-c64/sim/medium_tb.cpp"
	@build/sim/fes-c64-medium/Vmedium_top $(C64_MEDIUM_FIXTURE)/disk1.g64 \
		$(C64_MEDIUM_FIXTURE)/disk2.g64 $(C64_MEDIUM_FIXTURE)/disk2.d64 \
		+C64_DISK_HEX=$(C64_MEDIUM_FIXTURE)/disk1.hex

sim-fes-c64-medium-mailbox: c64-medium-fixture
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-medium-mailbox
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module mailbox_medium_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-medium-mailbox" \
		cores/fes-c64/sim/mailbox_medium_top.sv cores/fes-c64/rtl/c64_d64_medium.sv \
		cores/fes-c64/rtl/c64_disk_store.v cores/fes-common/rtl/fes_computer_mailbox.v \
		"$(CURDIR)/cores/fes-c64/sim/mailbox_medium_tb.cpp"
	@build/sim/fes-c64-medium-mailbox/Vmailbox_medium_top $(C64_MEDIUM_FIXTURE)/disk1.d64 \
		$(C64_MEDIUM_FIXTURE)/disk1.g64 $(C64_MEDIUM_FIXTURE)/disk2.d64 \
		$(C64_MEDIUM_FIXTURE)/disk2.g64 +C64_DISK_HEX=$(C64_MEDIUM_FIXTURE)/empty.hex

.PHONY: sim-fes-c64-sprite
sim-fes-c64-sprite:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sprite
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_sprite_fetch $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sprite" \
		cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		"$(CURDIR)/cores/fes-c64/sim/sprite_tb.cpp"
	@build/sim/fes-c64-sprite/Vc64_vic_sprite_fetch

.PHONY: sim-fes-c64-ba-timing
sim-fes-c64-ba-timing:
	$(require_local_sim)
	$(PYTHON) cores/fes-c64/sim/ba_timing_cases.py --verilator "$(VERILATOR)" \
		--build-dir build/sim/fes-c64-ba-timing -- $(C64_VERILATOR_FLAGS) $(C64_RTL)

.PHONY: sim-fes-c64-ready
sim-fes-c64-ready: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-ready
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module ready_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-ready" \
		cores/fes-c64/sim/ready_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/ready_tb.cpp"
	@build/sim/fes-c64-ready/Vready_sim_top "$(CURDIR)/build/sim/fes-c64-ready/firmware.hex"

.PHONY: sim-fes-c64-joyports
sim-fes-c64-joyports: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-joyports
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module joyports_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-joyports" \
		cores/fes-c64/sim/joyports_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/joyports_tb.cpp"
	@build/sim/fes-c64-joyports/Vjoyports_sim_top "$(CURDIR)/build/sim/fes-c64-joyports/firmware.hex"

.PHONY: sim-fes-c64-push
sim-fes-c64-push: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-push-bus build/sim/fes-c64-push
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-push-bus" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/push_bus_tb.cpp"
	@build/sim/fes-c64-push-bus/Vcpu6502
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module ready_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-push" \
		cores/fes-c64/sim/ready_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/push_tb.cpp"
	@build/sim/fes-c64-push/Vready_sim_top "$(CURDIR)/build/sim/fes-c64-push/firmware.hex"

.PHONY: sim-fes-c64-jsr
sim-fes-c64-jsr: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-jsr-bus build/sim/fes-c64-jsr
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-jsr-bus" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/jsr_bus_tb.cpp"
	@build/sim/fes-c64-jsr-bus/Vcpu6502
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module ready_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-jsr" \
		cores/fes-c64/sim/ready_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/jsr_tb.cpp"
	@build/sim/fes-c64-jsr/Vready_sim_top "$(CURDIR)/build/sim/fes-c64-jsr/firmware.hex"

.PHONY: sim-fes-c64-nmi
sim-fes-c64-nmi:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-nmi
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-nmi" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/nmi_tb.cpp"
	@build/sim/fes-c64-nmi/Vcpu6502

.PHONY: sim-fes-c64-irq
sim-fes-c64-irq:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-irq
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-irq" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/irq_tb.cpp"
	@build/sim/fes-c64-irq/Vcpu6502

.PHONY: sim-fes-c64-clock
sim-fes-c64-clock: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-clock
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module clock_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-clock" \
		cores/fes-c64/sim/clock_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/clock_tb.cpp"
	@build/sim/fes-c64-clock/Vclock_sim_top

.PHONY: sim-fes-c64-cadence
sim-fes-c64-cadence:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-cadence
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cadence_sim_top $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-O2" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-cadence" \
		cores/fes-c64/sim/cadence_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/cadence_tb.cpp"
	@build/sim/fes-c64-cadence/Vcadence_sim_top

.PHONY: sim-fes-c64-sax
sim-fes-c64-sax:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sax
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sax" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/sax_tb.cpp"
	@build/sim/fes-c64-sax/Vcpu6502

.PHONY: sim-fes-c64-axs
sim-fes-c64-axs:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-axs
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-axs" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/axs_tb.cpp"
	@build/sim/fes-c64-axs/Vcpu6502

.PHONY: sim-fes-c64-axs-oracle
sim-fes-c64-axs-oracle:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-axs-oracle
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-axs-oracle" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/axs_oracle_tb.cpp"
	@build/sim/fes-c64-axs-oracle/Vcpu6502

.PHONY: sim-fes-c64-rmw
sim-fes-c64-rmw:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-rmw
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module cpu6502 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-rmw" \
		cores/fes-common/rtl/cpu6502/cpu6502.v cores/fes-common/rtl/cpu6502/cpu6502_alu.v \
		"$(CURDIR)/cores/fes-c64/sim/rmw_tb.cpp"
	@build/sim/fes-c64-rmw/Vcpu6502

sim-fes-c64-gcr:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-gcr
	$(PYTHON) cores/fes-c64/sim/gcr_fixture.py --output build/sim/fes-c64-gcr
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_gcr_read $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-gcr" cores/fes-c64/rtl/c64_gcr_read.v \
		"$(CURDIR)/cores/fes-c64/sim/gcr_read_tb.cpp"
	@build/sim/fes-c64-gcr/Vc64_gcr_read build/sim/fes-c64-gcr/track-1.hex build/sim/fes-c64-gcr/blocks-1.hex 3 21
	@build/sim/fes-c64-gcr/Vc64_gcr_read build/sim/fes-c64-gcr/track-18.hex build/sim/fes-c64-gcr/blocks-18.hex 2 19
	@build/sim/fes-c64-gcr/Vc64_gcr_read build/sim/fes-c64-gcr/track-25.hex build/sim/fes-c64-gcr/blocks-25.hex 1 18
	@build/sim/fes-c64-gcr/Vc64_gcr_read build/sim/fes-c64-gcr/track-31.hex build/sim/fes-c64-gcr/blocks-31.hex 0 17

.PHONY: sim-fes-c64-checkpoint
sim-fes-c64-checkpoint: sim-fes-c64-boot-build sim-fes-c64-boot-oracle-build
	$(PYTHON) cores/fes-c64/sim/checkpoint_tb.py
	$(PYTHON) cores/fes-c64/sim/observer_tb.py

.PHONY: sim-fes-c64-video sim-fes-c64-rom sim-fes-c64-fetch sim-fes-c64-frame
sim-fes-c64-video:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-video" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/video_tb.cpp"
	@build/sim/fes-c64-video/Vc64_video_sim_top

.PHONY: sim-fes-c64-rom-primitive
sim-fes-c64-rom-primitive:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-rom-primitive
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_rom $(C64_VERILATOR_FLAGS) -UVERILATOR \
		--Mdir "$(CURDIR)/build/sim/fes-c64-rom-primitive" cores/fes-c64/rtl/c64_rom.v \
		cores/fes-c64/sim/rom_primitives.sv "$(CURDIR)/cores/fes-c64/sim/rom_tb.cpp"
	@build/sim/fes-c64-rom-primitive/Vc64_rom

sim-fes-c64-rom: c64-diagnostic sim-fes-c64-rom-primitive
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-rom
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_rom $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-rom" cores/fes-c64/rtl/c64_rom.v \
		"$(CURDIR)/cores/fes-c64/sim/rom_tb.cpp"
	@build/sim/fes-c64-rom/Vc64_rom +C64_FIRMWARE_HEX=build/diagnostics/fes-c64/rom-test.hex

.PHONY: sim-fes-c64-fetch sim-fes-c64-frame
sim-fes-c64-fetch:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-fetch build/sim/fes-c64-fetch-dynamic
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_fetch $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-fetch" cores/fes-c64/rtl/c64_vic_fetch.sv \
		"$(CURDIR)/cores/fes-c64/sim/fetch_tb.cpp"
	@build/sim/fes-c64-fetch/Vc64_vic_fetch
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_fetch $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-fetch-dynamic" cores/fes-c64/rtl/c64_vic_fetch.sv \
		"$(CURDIR)/cores/fes-c64/sim/fetch_dynamic_tb.cpp"
	@build/sim/fes-c64-fetch-dynamic/Vc64_vic_fetch

sim-fes-c64-frame:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-frame
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_frame_store $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-frame" cores/fes-c64/rtl/c64_frame_store.sv \
		"$(CURDIR)/cores/fes-c64/sim/frame_tb.cpp"
	@build/sim/fes-c64-frame/Vc64_frame_store
	@mkdir -p build/sim/fes-c64-frame-m10k
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_frame_store $(filter-out -DFES_SIMULATION,$(C64_VERILATOR_FLAGS)) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-frame-m10k" cores/fes-c64/rtl/c64_frame_store.sv cores/fes-c64/sim/frame_m10k.sv \
		"$(CURDIR)/cores/fes-c64/sim/frame_tb.cpp"
	@build/sim/fes-c64-frame-m10k/Vc64_frame_store

# The full c64 suite in four independent groups, so CI runs them as parallel
# matrix rows; sim-fes-c64 still runs everything.
.PHONY: sim-fes-c64-cpu-group sim-fes-c64-video-a-group sim-fes-c64-video-b-group sim-fes-c64-system-group sim-fes-c64-machine
sim-fes-c64-cpu-group: sim-fes-6502 sim-fes-c64-rmw sim-fes-c64-sax sim-fes-c64-axs sim-fes-c64-axs-oracle sim-fes-c64-jsr sim-fes-c64-push sim-fes-c64-irq sim-fes-c64-nmi sim-fes-c64-ready sim-fes-c64-clock sim-fes-c64-cadence
sim-fes-c64-video-a-group: sim-fes-c64-early-ntsc-timing sim-fes-c64-ntsc-timing sim-fes-c64-d021 sim-fes-c64-ba-timing sim-fes-c64-vic-timing sim-fes-c64-sprite-pal sim-fes-c64-open-graphics sim-fes-c64-graphics sim-fes-c64-border-position sim-fes-c64-scroll sim-fes-c64-graphics-modes
sim-fes-c64-video-b-group: sim-fes-c64-ntsc-display sim-fes-c64-collision-cpu sim-fes-c64-collisions sim-fes-c64-sprite-video sim-fes-c64-border sim-fes-c64-readback sim-fes-c64-vic sim-fes-c64-sprite sim-fes-c64-video sim-fes-c64-fetch sim-fes-c64-frame
sim-fes-c64-system-group: sim-fes-c64-openrom sim-fes-c64-write sim-fes-c64-tape sim-fes-c64-session sim-fes-c64-medium sim-fes-c64-medium-mailbox sim-fes-c64-sid c64-diagnostic sim-fes-c64-cia sim-fes-c64-cia-reference sim-fes-c64-color-ram sim-fes-c64-keyboard sim-fes-c64-joyports sim-fes-c64-drive sim-fes-c64-gcr sim-fes-c64-checkpoint sim-fes-c64-rom sim-fes-c64-machine
sim-fes-c64: sim-fes-c64-cpu-group sim-fes-c64-video-a-group sim-fes-c64-video-b-group sim-fes-c64-system-group
sim-fes-c64-machine: c64-diagnostic
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-machine" \
		cores/fes-c64/sim/c64_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/machine_tb.cpp"
	$(PYTHON) cores/fes-c64/sim/diagnostic_cases.py \
		--model build/sim/fes-c64-machine/Vc64_sim_top --diagnostic-dir $(C64_DIAGNOSTIC)

.PHONY: build-fes-c64
build-fes-c64:
	$(SHARED_MAKE_ENV)$(PYTHON) scripts/build_fes_c64_oss.py --root "$(CURDIR)"$(if $(strip $(CACHE_ROOT)), --cache-root "$(CACHE_ROOT)",)

toolchain-fes-c64:
	@$(FES_SHARED_MAKE_ENV)$(FES_TOOLCHAIN_CACHE_ENV) FES_TOOLCHAIN_LOCKFILE="$(CURDIR)/cores/fes-c64/toolchain.lock" $(if $(strip $(FES_TOOLCHAIN_CACHE_ROOT_EFFECTIVE)),,FES_TOOLCHAIN_ROOT="$(CURDIR)/build/toolchain/fes-c64") \
	FES_TOOLCHAIN_GPU_ROUTER=HIP \
	FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' scripts/bootstrap.sh

.PHONY: sim-fes-c64-sprite-video
sim-fes-c64-sprite-video:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sprite-video
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sprite-video" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/sprite_video_tb.cpp"
	@build/sim/fes-c64-sprite-video/Vc64_video_sim_top

.PHONY: sim-fes-c64-border
sim-fes-c64-border:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-border
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-border" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/border_tb.cpp"
	@build/sim/fes-c64-border/Vc64_video_sim_top

.PHONY: sim-fes-c64-readback
sim-fes-c64-readback:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-readback
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-readback" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/readback_tb.cpp"
	@build/sim/fes-c64-readback/Vc64_video_sim_top

.PHONY: sim-fes-c64-collisions
sim-fes-c64-collisions:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-collisions
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_collisions $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-collisions" cores/fes-c64/rtl/c64_vic_collisions.sv \
		"$(CURDIR)/cores/fes-c64/sim/collision_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-collisions/Vc64_vic_collisions

.PHONY: sim-fes-c64-collision-cpu
sim-fes-c64-collision-cpu:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-collision-cpu
	$(PYTHON) cores/fes-c64/sim/collision_cpu_program.py --output build/sim/fes-c64-collision-cpu/program.bin
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module ready_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-collision-cpu" \
		cores/fes-c64/sim/ready_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/collision_cpu_tb.cpp"
	@build/sim/fes-c64-collision-cpu/Vready_sim_top "$(CURDIR)/build/sim/fes-c64-collision-cpu/firmware.hex" "$(CURDIR)/build/sim/fes-c64-collision-cpu/program.bin"

.PHONY: sim-fes-c64-border-position
sim-fes-c64-border-position:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-border-position
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-border-position" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/border_position_tb.cpp"
	@build/sim/fes-c64-border-position/Vc64_video_sim_top

.PHONY: sim-fes-c64-scroll
sim-fes-c64-scroll:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-scroll
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-scroll" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/scroll_tb.cpp"
	@build/sim/fes-c64-scroll/Vc64_video_sim_top

.PHONY: sim-fes-c64-graphics-modes
sim-fes-c64-graphics-modes:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-graphics-modes
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-graphics-modes" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/graphics_modes_tb.cpp"
	@build/sim/fes-c64-graphics-modes/Vc64_video_sim_top

.PHONY: sim-fes-c64-graphics
sim-fes-c64-graphics:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-graphics
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_graphics_pixels $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-graphics" cores/fes-c64/rtl/c64_vic_graphics_pixels.sv \
		"$(CURDIR)/cores/fes-c64/sim/graphics_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-graphics/Vc64_vic_graphics_pixels

.PHONY: sim-fes-c64-open-graphics
sim-fes-c64-open-graphics:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-open-graphics
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_video_sim_top $(C64_VERILATOR_FLAGS) --public-flat-rw \
		--Mdir "$(CURDIR)/build/sim/fes-c64-open-graphics" \
		cores/fes-c64/sim/video_sim_top.sv cores/fes-c64/rtl/c64_vic.v cores/fes-c64/rtl/c64_vic_graphics_pixels.sv cores/fes-c64/rtl/c64_vic_sprite_pixels.sv cores/fes-c64/rtl/c64_vic_collisions.sv cores/fes-c64/rtl/c64_vic_fetch.sv cores/fes-c64/rtl/c64_vic_sprite_fetch.sv \
		cores/fes-c64/rtl/c64_frame_store.sv \
		cores/fes-c64/rtl/c64_ram.v cores/fes-c64/rtl/c64_color_ram.v \
		"$(CURDIR)/cores/fes-c64/sim/open_graphics_tb.cpp"
	@build/sim/fes-c64-open-graphics/Vc64_video_sim_top

.PHONY: sim-fes-c64-sid-audio
sim-fes-c64-sid-audio:
	$(require_local_sim)
	@for prepared in 0 1; do \
		mkdir -p "$(CURDIR)/build/sim/fes-c64-sid-audio-$$prepared"; \
		$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -j 2 -O2 $(C64_VERILATOR_FLAGS) \
			-CFLAGS "-std=c++17 -O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
			--top-module sid_audio_sim_top -GPREPARED=$$prepared \
			--Mdir "$(CURDIR)/build/sim/fes-c64-sid-audio-$$prepared" \
			cores/fes-c64/sim/sid_audio_sim_top.sv \
			cores/fes-c64/rtl/c64_sid.v cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv \
			cores/fes-c64/rtl/c64_sid_envelope.sv $(C64_SID_AUDIO_SOURCES) \
			"$(CURDIR)/cores/fes-c64/sim/sid_audio_tb.cpp" || exit $$?; \
		build/sim/fes-c64-sid-audio-$$prepared/Vsid_audio_sim_top || exit $$?; \
	done

# Production voice scheduling with the development MOS8580 audio stage.
.PHONY: sim-fes-c64-sid-8580
sim-fes-c64-sid-8580:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-8580
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -j 2 -O2 $(C64_VERILATOR_FLAGS) \
		--top-module c64_sid -GFILTER_AUDIO=1 \
		-GSEQUENCE_VOICES=1 -GPREPARE_PHASE=1 -GPREPARE_ENVELOPE=1 \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-8580" \
		cores/fes-c64/rtl/c64_sid.v cores/fes-c64/rtl/c64_sid_oscillator.sv \
		cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		$(C64_SID_AUDIO_SOURCES) "$(CURDIR)/cores/fes-c64/sim/sid_8580_tb.cpp"
	@gzip -dc cores/fes-c64/sim/sid_8580_reference.bin.gz > build/sim/fes-c64-sid-8580/reference.bin
	@build/sim/fes-c64-sid-8580/Vc64_sid build/sim/fes-c64-sid-8580/reference.bin

.PHONY: sim-fes-c64-sid-6581-regions
sim-fes-c64-sid-6581-regions: sim-fes-c64-boot-build sim-fes-c64-boot-ntsc-build
	$(PYTHON) cores/fes-c64/sim/sid_6581_regions_tb.py

.PHONY: sim-fes-c64-sid
sim-fes-c64-sid: sim-fes-c64-sid-6581-regions sim-fes-c64-sid-8580 sim-fes-c64-sid-audio sim-fes-c64-sid-envelope-prepared sim-fes-c64-sid-prepared sim-fes-c64-sid-envelope sim-fes-c64-sid-oscillator sim-fes-c64-sid-osc3 sim-fes-c64-sid-coupling sim-fes-c64-sid-phase sim-fes-c64-sid-sequenced sim-fes-c64-sid-sequenced-osc3 sim-fes-c64-sid-sequenced-mix sim-fes-c64-sid-svf
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid" \
		cores/fes-c64/sim/sid_sim_top.sv cores/fes-c64/rtl/c64_sid.v cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_tb.cpp"
	@build/sim/fes-c64-sid/Vc64_sid_sim_top

.PHONY: sim-fes-c64-sid-oscillator sim-fes-c64-sid-osc3
sim-fes-c64-sid-oscillator:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-oscillator
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module oscillator_sim_top $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-oscillator" \
		cores/fes-c64/sim/sid_oscillator_sim_top.sv cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_oscillator_tb.cpp"
	@build/sim/fes-c64-sid-oscillator/Voscillator_sim_top

sim-fes-c64-sid-osc3:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-osc3
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_sim_top $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-osc3" \
		cores/fes-c64/sim/sid_sim_top.sv cores/fes-c64/rtl/c64_sid.v \
		cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_oscillator_bus_tb.cpp"
	@build/sim/fes-c64-sid-osc3/Vc64_sid_sim_top

.PHONY: sim-fes-c64-sid-coupling
sim-fes-c64-sid-coupling:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-coupling
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module sid_coupling_sim_top $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-coupling" \
		cores/fes-c64/sim/sid_coupling_sim_top.sv cores/fes-c64/rtl/c64_sid.v \
		cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_coupling_tb.cpp"
	@build/sim/fes-c64-sid-coupling/Vsid_coupling_sim_top

.PHONY: sim-fes-c64-sid-phase
sim-fes-c64-sid-phase:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-phase
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module sid_coupling_sim_top -GPREPARE_PHASE=1 $(C64_VERILATOR_FLAGS) -CFLAGS "-DC64_PREPARED_PHASE" \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-phase" \
		cores/fes-c64/sim/sid_coupling_sim_top.sv cores/fes-c64/rtl/c64_sid.v \
		cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_coupling_tb.cpp"
	@build/sim/fes-c64-sid-phase/Vsid_coupling_sim_top

.PHONY: sim-fes-c64-sid-svf
sim-fes-c64-sid-svf:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-svf
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module sid_svf_sim_top $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-svf" \
		cores/fes-c64/sim/sid_svf_sim_top.sv cores/fes-c64/rtl/c64_sid_svf.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_svf_tb.cpp"
	@build/sim/fes-c64-sid-svf/Vsid_svf_sim_top

.PHONY: sim-fes-c64-sid-sequenced sim-fes-c64-sid-sequenced-osc3 sim-fes-c64-sid-sequenced-mix
# Sequenced voices: the same pinned reSID coupling, OSC3 and mix fixtures with
# each voice's waveform stage one SYS edge after Phi (the motherboard build).
sim-fes-c64-sid-sequenced:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-sequenced
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module sid_coupling_sim_top -GPREPARE_PHASE=1 -GSEQUENCE_VOICES=1 $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-DC64_PREPARED_PHASE -DC64_SEQUENCED_VOICES" \
		-CFLAGS "-O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-sequenced" \
		cores/fes-c64/sim/sid_coupling_sim_top.sv cores/fes-c64/rtl/c64_sid.v \
		cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_coupling_tb.cpp"
	@build/sim/fes-c64-sid-sequenced/Vsid_coupling_sim_top

sim-fes-c64-sid-sequenced-osc3:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-sequenced-osc3
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_sim_top -GPREPARE_PHASE=1 -GPREPARE_ENVELOPE=1 -GSEQUENCE_VOICES=1 $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-DC64_SEQUENCED_VOICES -O3" -MAKEFLAGS "OPT_FAST=-O3 OPT_SLOW=-O3 OPT_GLOBAL=-O3" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-sequenced-osc3" \
		cores/fes-c64/sim/sid_sim_top.sv cores/fes-c64/rtl/c64_sid.v \
		cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_oscillator_bus_tb.cpp"
	@build/sim/fes-c64-sid-sequenced-osc3/Vc64_sid_sim_top

sim-fes-c64-sid-sequenced-mix:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-sequenced-mix
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_sim_top -GPREPARE_PHASE=1 -GPREPARE_ENVELOPE=1 -GSEQUENCE_VOICES=1 $(C64_VERILATOR_FLAGS) \
		-CFLAGS "-DC64_SEQUENCED_VOICES" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-sequenced-mix" \
		cores/fes-c64/sim/sid_sim_top.sv cores/fes-c64/rtl/c64_sid.v cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_tb.cpp"
	@build/sim/fes-c64-sid-sequenced-mix/Vc64_sid_sim_top

.PHONY: sim-fes-c64-sid-envelope
sim-fes-c64-sid-envelope:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-envelope
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_envelope $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-envelope" \
		cores/fes-c64/rtl/c64_sid_envelope.sv "$(CURDIR)/cores/fes-c64/sim/sid_envelope_tb.cpp"
	@build/sim/fes-c64-sid-envelope/Vc64_sid_envelope

.PHONY: sim-fes-c64-sid-envelope-prepared sim-fes-c64-sid-prepared
sim-fes-c64-sid-envelope-prepared:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-envelope-prepared
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_envelope -GPREPARE_STATE=1 $(C64_VERILATOR_FLAGS) -CFLAGS "-DC64_PREPARED_ENVELOPE" \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-envelope-prepared" \
		cores/fes-c64/rtl/c64_sid_envelope.sv "$(CURDIR)/cores/fes-c64/sim/sid_envelope_tb.cpp"
	@build/sim/fes-c64-sid-envelope-prepared/Vc64_sid_envelope

sim-fes-c64-sid-prepared:
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-sid-prepared
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sid_sim_top -GPREPARE_PHASE=1 -GPREPARE_ENVELOPE=1 $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sid-prepared" \
		cores/fes-c64/sim/sid_sim_top.sv cores/fes-c64/rtl/c64_sid.v cores/fes-c64/rtl/c64_sid_oscillator.sv cores/fes-c64/rtl/c64_sid_wave_tables.sv cores/fes-c64/rtl/c64_sid_envelope.sv \
		"$(CURDIR)/cores/fes-c64/sim/sid_tb.cpp"
	@build/sim/fes-c64-sid-prepared/Vc64_sid_sim_top

.PHONY: sim-fes-c64-sprite-pal
sim-fes-c64-sprite-pal:
	$(require_local_sim)
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_vic_sprite_pixels $(C64_VERILATOR_FLAGS) -GROW_DATA_DOT=5 \
		--Mdir "$(CURDIR)/build/sim/fes-c64-sprite-pal" cores/fes-c64/rtl/c64_vic_sprite_pixels.sv \
		"$(CURDIR)/cores/fes-c64/sim/sprite_pal_tb.cpp" -CFLAGS '-O2 -std=c++17'
	@build/sim/fes-c64-sprite-pal/Vc64_vic_sprite_pixels

.PHONY: sim-fes-c64-session
sim-fes-c64-session:
	$(require_local_sim)
	$(PYTHON) -m scripts.sim_fes_c64_session --verilator "$(VERILATOR)"

sim-fes-c64-smoke: c64-diagnostic sim-fes-c64-paln-timing sim-fes-c64-paln-display sim-fes-c64-early-ntsc-timing sim-fes-c64-ntsc-timing sim-fes-c64-sid-8580
	$(require_local_sim)
	@mkdir -p build/sim/fes-c64-machine
	$(VERILATOR) $(VERILATOR_WAIVERS) --cc --exe --build -O2 --top-module c64_sim_top $(C64_VERILATOR_FLAGS) \
		--Mdir "$(CURDIR)/build/sim/fes-c64-machine" \
		cores/fes-c64/sim/c64_sim_top.sv $(C64_RTL) \
		"$(CURDIR)/cores/fes-c64/sim/machine_tb.cpp"
	$(PYTHON) cores/fes-c64/sim/diagnostic_cases.py --case positive \
		--model build/sim/fes-c64-machine/Vc64_sim_top --diagnostic-dir $(C64_DIAGNOSTIC)
