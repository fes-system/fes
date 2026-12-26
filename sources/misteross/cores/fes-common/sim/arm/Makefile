# SPDX-License-Identifier: GPL-3.0-or-later
VERILATOR ?= verilator
BUILD ?= build
RTL := ../../rtl/arm/fes_arm.sv
FLAGS := -Wall --top-module fes_arm

.PHONY: test lint
test: lint $(BUILD)/v4/Vfes_arm $(BUILD)/v5/Vfes_arm
	$(BUILD)/v4/Vfes_arm
	$(BUILD)/v5/Vfes_arm

lint:
	$(VERILATOR) --lint-only $(FLAGS) $(RTL)
	$(VERILATOR) --lint-only $(FLAGS) "-GARMV5=1'b1" $(RTL)

$(BUILD)/v4/Vfes_arm: PROFILE = 0
$(BUILD)/v5/Vfes_arm: PROFILE = 1
$(BUILD)/v4/Vfes_arm $(BUILD)/v5/Vfes_arm: $(RTL) arm_tb.cpp Makefile
	@mkdir -p $(@D)
	$(VERILATOR) --cc --exe --build $(FLAGS) "-GARMV5=1'b$(PROFILE)" \
		-CFLAGS "-std=c++17 -DPROFILE=$(PROFILE)" --Mdir $(@D) $(RTL) $(abspath arm_tb.cpp)
