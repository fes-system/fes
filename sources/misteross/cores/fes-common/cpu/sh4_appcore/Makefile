# SPDX-License-Identifier: GPL-3.0-or-later
CC ?= gcc
PYTHON ?= python3
APPCORE_INC := $(abspath ../../../../../FogCast/appcore/include)
BUILD_DIR ?= build

CFLAGS := -std=c11 -O2 -Wall -Wextra -Werror -I$(APPCORE_INC) -I.
SRCS := sh4_interp.c sh4_jit_arm64.c sh4_appcore.c

.PHONY: all test elf clean

all: test

test: $(BUILD_DIR)/test_sh4_appcore
	./$(BUILD_DIR)/test_sh4_appcore

$(BUILD_DIR)/test_sh4_appcore: $(SRCS) test_sh4_appcore.c fes_sh4_bridge.h sh4_state.h sh4_jit_arm64.h
	mkdir -p $(BUILD_DIR)
	$(CC) $(CFLAGS) $(SRCS) test_sh4_appcore.c -lm -o $@

elf:
	mkdir -p $(BUILD_DIR)
	$(PYTHON) ../../../../scripts/build_appcore_elf.py \
		-I. \
		-o $(BUILD_DIR)/sh4_appcore.elf \
		$(SRCS)

clean:
	rm -rf $(BUILD_DIR)
