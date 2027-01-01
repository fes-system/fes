# SPDX-License-Identifier: GPL-3.0-or-later
# Simulations of the shared floppy parts. Run from anywhere: make -C <this directory> TARGET
#   test     all of the next three
#   lint     Verilator lint
#   tracks   the head over an image of raw tracks, against a model (tracks_tb.cpp)
#   read     sectors, IDs and whole tracks through the head, the separator and the reader (read_tb.cpp)
VERILATOR ?= verilator
RTL := ../../rtl/floppy
BUILD ?= build
JOBS ?= $(shell nproc)
PARTS := $(addprefix $(RTL)/, floppy_clock.sv floppy_tracks.sv floppy_separator.sv floppy_reader.sv)
VFLAGS := --cc --exe --build -j $(JOBS) -O3 -Wall -Wno-fatal --x-assign unique --x-initial unique \
	-CFLAGS "-std=c++17 -I$(CURDIR)" -MAKEFLAGS "OPT_FAST=-O2 OPT_GLOBAL=-O2"

.PHONY: test lint tracks read
test: lint tracks read

lint:
	$(VERILATOR) --lint-only -Wall --top-module floppy_read_top $(PARTS) floppy_read_top.sv

$(BUILD)/tracks/Vfloppy_tracks: $(RTL)/floppy_tracks.sv tests.vlt tracks_tb.cpp
	@mkdir -p $(BUILD)
	$(VERILATOR) $(VFLAGS) --top-module floppy_tracks --Mdir $(@D) \
		tests.vlt $< $(abspath tracks_tb.cpp) > $(@D).log || { tail -40 $(@D).log; exit 1; }
tracks: $(BUILD)/tracks/Vfloppy_tracks
	@printf '%s\n' '--seed 1' '--seed 2' '--seed 3 --gaps' '--seed 4 --gaps' | xargs -P $(JOBS) -L 1 $<

$(BUILD)/read/Vfloppy_read_top: $(PARTS) floppy_read_top.sv read_tb.cpp mfm_track.hpp
	@mkdir -p $(BUILD)
	$(VERILATOR) $(VFLAGS) --top-module floppy_read_top --Mdir $(@D) \
		$(PARTS) floppy_read_top.sv $(abspath read_tb.cpp) > $(@D).log || { tail -40 $(@D).log; exit 1; }
read: $(BUILD)/read/Vfloppy_read_top
	@$< --seed 1
