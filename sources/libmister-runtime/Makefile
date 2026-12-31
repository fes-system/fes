# Copyright 2026 FogCast contributors
# SPDX-License-Identifier: GPL-3.0-or-later

SHELL := /bin/bash

CXX ?= c++
AR ?= ar
NM ?= nm
CXXFILT ?= c++filt
TARGET_CXX ?= arm-none-linux-gnueabihf-g++
TARGET_AR ?= arm-none-linux-gnueabihf-ar

BUILD_DIR ?= build
ARCHIVE := $(BUILD_DIR)/libmister-runtime.a
DAEMON := $(BUILD_DIR)/mister-runtime
VERSION_INPUT := $(BUILD_DIR)/.mister-runtime-version
FEATURE_INPUT := $(BUILD_DIR)/.mister-runtime-features
ENABLE_DE25_STATIC ?= 0
ifneq ($(ENABLE_DE25_STATIC),0)
ifneq ($(ENABLE_DE25_STATIC),1)
$(error ENABLE_DE25_STATIC must be 0 or 1)
endif
endif

VERSION_DIRTY = $(shell test -z "$$(git status --porcelain --untracked-files=normal -- .)" || printf '%s' -dirty)
MISTER_RUNTIME_VERSION ?= git-$(shell git rev-parse --short=12 HEAD)$(VERSION_DIRTY)

CPPFLAGS := -D_FILE_OFFSET_BITS=64 -Iinclude -Isrc -isystem third_party/toml11/include -isystem third_party/tinysoundfont
CPPFLAGS += -DMISTER_RUNTIME_ENABLE_DE25_STATIC=$(ENABLE_DE25_STATIC)
TEST_CPPFLAGS := $(CPPFLAGS) -Itests/support
CXXFLAGS ?= -O2 -std=c++14 -Wall -Wextra -Werror -pthread -MMD -MP

# GNU ar accepts -D (deterministic). BSD/Apple ar does not; ZERO_AR_DATE=1
# already zeros timestamps on those implementations.
ifeq ($(shell $(AR) --help 2>&1 | grep -Ec '(^|[[:space:]])(\[D\]|-D)([[:space:]]|$$)'),0)
AR_CREATE_FLAGS := rcs
else
AR_CREATE_FLAGS := rcsD
endif

# GNU ld uses --whole-archive so omitted native members fail at link.
# Apple ld uses -force_load for the same archive closure.
ifeq ($(shell $(CXX) --version 2>/dev/null | grep -c 'Apple clang'),0)
DAEMON_ARCHIVE_LINK = -Wl,--whole-archive $(ARCHIVE) -Wl,--no-whole-archive
else
DAEMON_ARCHIVE_LINK = -Wl,-force_load,$(ARCHIVE)
endif

LIB_SOURCES := src/native/mister_cartridge.cpp src/native/mister_pce_cd.cpp src/native/raw_cd_file.cpp src/native/mister_megacd.cpp src/native/mister_sd.cpp src/native/mister_keyboard.cpp src/native/mister_psx.cpp src/native/linux/spi.cpp \
	src/runtime.cpp \
	src/linux/cpu_hdmi.cpp \
	src/linux/appcore_host.cpp \
	src/linux/native_capture.cpp \
	src/linux/audio_tap.cpp \
	src/daemon/json.cpp \
	src/native/artifacts.cpp \
	src/native/appcore_elf.cpp \
	src/native/core_package.cpp \
	src/native/core_composition.cpp \
	src/native/core_data.cpp \
	src/native/media_data.cpp \
	src/native/ata_disk.cpp \
	src/native/atapi_cd.cpp \
	src/native/atapi_cd_service.cpp \
	src/native/mpu401.cpp \
	src/native/mpu401_service.cpp \
	src/native/mpu401_tsf.cpp \
	src/native/pc386_serial.cpp \
	src/native/pc386_serial_service.cpp \
	src/native/pc386_net.cpp \
	src/native/pc386_net_service.cpp \
	src/native/core_driver.cpp \
	src/native/fes_gp.cpp \
	src/native/de25_computer.cpp \
	src/native/de25_ata_paged.cpp \
	src/native/de25_nds_loader.cpp \
	src/native/de25_model3_loader.cpp \
	src/native/de25_hps_window.cpp \
	src/native/de25_core_driver.cpp \
	src/native/de25_mister_shell.cpp \
	src/native/mister_arcade.cpp \
	src/native/mister_neogeo.cpp \
	src/native/mister_n64.cpp \
	src/native/de25_pr_control.cpp \
	src/native/de25_hdmi_pr_shell.cpp \
	src/native/de25_hdmi_pr_shell_session.cpp \
	src/native/menu_display.cpp \
	src/native/linux/menu_window.cpp \
	src/native/linux/de25_menu.cpp \
	src/native/diagnostic.cpp \
	src/native/sha256.cpp \
	src/native/input.cpp \
	src/native/video_recipe.cpp \
	src/native/video.cpp \
	src/native/hardware.cpp \
	src/native/linux/de25_fpga_manager.cpp \
	src/native/linux/fpga_manager.cpp \
	src/native/linux/i2c.cpp \
	src/native/linux/mmio.cpp \
	src/native/linux/window_driver.cpp \
	src/native/linux/coherent_arena_driver.cpp \
	src/linux/production_hardware.cpp
LIB_OBJECTS := $(patsubst %.cpp,$(BUILD_DIR)/%.o,$(LIB_SOURCES)) \
	$(BUILD_DIR)/src/native/linux/linux_input.o
PROTOCOL_SOURCES := \
	src/daemon/protocol.cpp \
	src/daemon/protocol_parse_helpers.cpp \
	src/daemon/protocol_requests_load.cpp \
	src/daemon/protocol_encode.cpp
DAEMON_SOURCES := \
	$(PROTOCOL_SOURCES) \
	src/daemon/controller.cpp \
	src/daemon/server.cpp \
	src/daemon/menu_frame_transport.cpp \
	src/daemon/main.cpp \
	src/linux/stderr_log.cpp
DAEMON_OBJECTS := $(patsubst %.cpp,$(BUILD_DIR)/%.o,$(DAEMON_SOURCES))
DEPENDENCIES := $(LIB_OBJECTS:.o=.d) $(DAEMON_OBJECTS:.o=.d)

TEST_BINS := \
 $(BUILD_DIR)/tests/unit/de25_fpga_manager_test \
 $(BUILD_DIR)/tests/unit/production_hardware_test \
 $(BUILD_DIR)/tests/unit/menu_frame_transport_test \
	$(BUILD_DIR)/tests/unit/menu_window_test \
	$(BUILD_DIR)/tests/unit/de25_menu_test \
	$(BUILD_DIR)/tests/unit/de25_ata_paged_test \
	$(BUILD_DIR)/tests/unit/de25_nds_stream_test \
	$(BUILD_DIR)/tests/unit/de25_nds_test \
	$(BUILD_DIR)/tests/unit/de25_model3_test \
	$(BUILD_DIR)/tests/unit/de25_hps_window_test \
	$(BUILD_DIR)/tests/unit/menu_display_test \
	$(BUILD_DIR)/tests/unit/runtime_test \
	$(BUILD_DIR)/tests/unit/cpu_hdmi_test \
	$(BUILD_DIR)/tests/unit/appcore_host_test \
	$(BUILD_DIR)/tests/unit/audio_tap_test \
	$(BUILD_DIR)/tests/unit/diagnostic_test \
	$(BUILD_DIR)/tests/unit/artifacts_test \
	$(BUILD_DIR)/tests/unit/core_package_test \
	$(BUILD_DIR)/tests/unit/core_composition_test \
	$(BUILD_DIR)/tests/unit/keyboard_events_test \
	$(BUILD_DIR)/tests/unit/core_data_test \
	$(BUILD_DIR)/tests/unit/ata_disk_test \
	$(BUILD_DIR)/tests/unit/atapi_cd_test \
	$(BUILD_DIR)/tests/unit/atapi_cd_service_test \
	$(BUILD_DIR)/tests/unit/mpu401_test \
	$(BUILD_DIR)/tests/unit/mpu401_service_test \
	$(BUILD_DIR)/tests/unit/mpu401_tsf_test \
	$(BUILD_DIR)/tests/unit/pc386_serial_test \
	$(BUILD_DIR)/tests/unit/pc386_serial_service_test \
	$(BUILD_DIR)/tests/unit/pc386_net_test \
	$(BUILD_DIR)/tests/unit/pc386_net_service_test \
	$(BUILD_DIR)/tests/unit/media_data_test \
	$(BUILD_DIR)/tests/unit/fes_gp_test \
	$(BUILD_DIR)/tests/unit/de25_computer_test \
	$(BUILD_DIR)/tests/unit/de25_dreamcast_test \
	$(BUILD_DIR)/tests/unit/de25_pr_control_test \
	$(BUILD_DIR)/tests/unit/de25_hdmi_pr_shell_test \
	$(BUILD_DIR)/tests/unit/native_hardware_test \
	$(BUILD_DIR)/tests/unit/megadrive_test \
	$(BUILD_DIR)/tests/unit/spi_test \
	$(BUILD_DIR)/tests/unit/de25_mister_shell_test \
	$(BUILD_DIR)/tests/unit/mister_psx_test \
	$(BUILD_DIR)/tests/unit/fpga_manager_test \
	$(BUILD_DIR)/tests/unit/mmio_test \
	$(BUILD_DIR)/tests/unit/window_driver_test \
	$(BUILD_DIR)/tests/unit/coherent_arena_driver_test \
	$(BUILD_DIR)/tests/unit/off_t_test \
	$(BUILD_DIR)/tests/unit/video_recipe_test \
	$(BUILD_DIR)/tests/unit/adv7513_test \
	$(BUILD_DIR)/tests/unit/i2c_test \
	$(BUILD_DIR)/tests/unit/input_test \
	$(BUILD_DIR)/tests/unit/video_test \
	$(BUILD_DIR)/tests/unit/protocol_test \
	$(BUILD_DIR)/tests/integration/daemon_server_test
TEST_HEADERS := $(wildcard \
	include/libmister-runtime/*.h \
	src/*.hpp \
	src/native/*.hpp \
	src/native/generated/*.hpp \
	src/native/linux/*.hpp \
	src/native/linux/*.h \
	src/daemon/*.hpp \
	src/linux/*.hpp \
	third_party/toml11/include/*.hpp \
	third_party/toml11/include/toml/*.hpp \
	third_party/tinysoundfont/*.h \
	tests/support/*.hpp)

.PHONY: all clean test test-routine run-tests incremental-build-test version-build-test \
	force-version sanitize tsan archive-audit active-tree-test \
	hardware-support-truth-test target menu-pattern-client de25-hdmi-pr-shell

.DEFAULT_GOAL := all
all: $(ARCHIVE) $(DAEMON)

.PHONY: force-features
ifneq ($(shell cat "$(FEATURE_INPUT)" 2>/dev/null),$(ENABLE_DE25_STATIC))
$(FEATURE_INPUT): force-features
endif
$(FEATURE_INPUT):
	@mkdir -p "$(dir $@)"
	@temporary="$@.tmp"; printf '%s\n' '$(ENABLE_DE25_STATIC)' >"$$temporary"; \
	if ! cmp -s "$$temporary" "$@"; then mv -f "$$temporary" "$@"; \
	else rm -f -- "$$temporary"; fi

$(BUILD_DIR)/src/daemon/main.o: CPPFLAGS += \
	-DMISTER_RUNTIME_VERSION=\"$(MISTER_RUNTIME_VERSION)\"
$(BUILD_DIR)/src/daemon/main.o: $(VERSION_INPUT)

$(VERSION_INPUT): force-version
	@mkdir -p "$(dir $@)"
	@temporary="$@.tmp"; \
	printf '%s\n' '$(MISTER_RUNTIME_VERSION)' >"$$temporary"; \
	if ! cmp -s "$$temporary" "$@"; then mv -f "$$temporary" "$@"; \
	else rm -f -- "$$temporary"; fi

$(BUILD_DIR)/%.o: %.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) -c "$<" -o "$@"

$(BUILD_DIR)/src/native/linux/linux_input.o: src/native/linux/input.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) -c "$<" -o "$@"

$(ARCHIVE): $(LIB_OBJECTS) Makefile
	@mkdir -p "$(dir $@)"
	rm -f "$@"
	ZERO_AR_DATE=1 $(AR) $(AR_CREATE_FLAGS) "$@" $(LIB_OBJECTS)

$(DAEMON): $(DAEMON_OBJECTS) $(ARCHIVE)
	$(CXX) $(CXXFLAGS) $(DAEMON_OBJECTS) \
		$(DAEMON_ARCHIVE_LINK) \
		$(LDFLAGS) $(LDLIBS) -o "$@"

.PHONY: de25-computer
de25-computer: $(BUILD_DIR)/tools/de25-computer

$(BUILD_DIR)/tools/de25-computer: tools/de25_computer_client.cpp src/native/de25_computer.cpp src/native/linux/mmio.cpp src/native/de25_computer.hpp src/native/generated/fes_de25_computer.hpp src/native/linux/de25_computer_mmio.hpp
	@mkdir -p $(dir $@)
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) tools/de25_computer_client.cpp src/native/de25_computer.cpp src/native/linux/mmio.cpp -o $@

.PHONY: de25-hdmi-pr-shell
de25-hdmi-pr-shell: $(BUILD_DIR)/tools/de25-hdmi-pr-shell

$(BUILD_DIR)/tools/de25-hdmi-pr-shell: tools/de25_hdmi_pr_shell_ctl.cpp $(ARCHIVE)
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) tools/de25_hdmi_pr_shell_ctl.cpp $(ARCHIVE) $(LDFLAGS) $(LDLIBS) -o "$@"

menu-pattern-client: $(BUILD_DIR)/tools/menu-pattern-client

.PHONY: de25-framebuffer
de25-framebuffer: $(BUILD_DIR)/tools/de25-framebuffer

$(BUILD_DIR)/tools/de25-framebuffer: tools/de25_framebuffer.cpp tools/runtime_socket.hpp tools/de25_menu_frame.hpp src/native/linux/de25_dma.h src/native/generated/fes_de25_scanout.hpp src/daemon/menu_frame_transport.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) $(LDFLAGS) -o "$@"

$(BUILD_DIR)/tools/menu-pattern-client: tools/menu_pattern_client.cpp tools/runtime_socket.hpp src/daemon/menu_frame_transport.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/integration/daemon_server_test: $(BUILD_DIR)/tools/menu-pattern-client

$(BUILD_DIR)/tests/unit/menu_frame_transport_test: tests/unit/menu_frame_transport_test.cpp src/daemon/menu_frame_transport.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/cpu_hdmi_test: tests/unit/cpu_hdmi_test.cpp \
		src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp \
		src/native/linux/coherent_arena_driver.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/audio_tap_test: tests/unit/audio_tap_test.cpp \
		src/linux/audio_tap.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/runtime_test: tests/unit/runtime_test.cpp \
		tests/support/fake_hardware.cpp tests/support/capture_log.cpp \
		 src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp src/native/diagnostic.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) tests/unit/runtime_test.cpp \
		tests/support/fake_hardware.cpp tests/support/capture_log.cpp \
		 src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp src/native/diagnostic.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp -o "$@"

$(BUILD_DIR)/tests/unit/diagnostic_test: tests/unit/diagnostic_test.cpp \
		src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/diagnostic_test.cpp \
		src/native/diagnostic.cpp -o "$@"

$(BUILD_DIR)/tests/unit/artifacts_test: tests/unit/artifacts_test.cpp \
		src/native/artifacts.cpp src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/artifacts_test.cpp \
		src/native/artifacts.cpp src/native/diagnostic.cpp -o "$@"

$(BUILD_DIR)/tests/unit/appcore_host_test: tests/unit/appcore_host_test.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/appcore_host_test.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp -o "$@"

$(BUILD_DIR)/tests/unit/core_package_test: tests/unit/core_package_test.cpp \
		src/native/core_package.cpp src/native/appcore_elf.cpp src/native/core_driver.cpp src/native/sha256.cpp src/native/artifacts.cpp \
		src/native/diagnostic.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/core_package_test.cpp \
		src/native/core_package.cpp src/native/appcore_elf.cpp src/native/core_driver.cpp src/native/sha256.cpp \
		src/native/artifacts.cpp src/native/diagnostic.cpp src/daemon/json.cpp -o "$@"

$(BUILD_DIR)/tests/unit/keyboard_events_test: tests/unit/keyboard_events_test.cpp src/native/keyboard_events.hpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/keyboard_events_test.cpp -o "$@"

$(BUILD_DIR)/tests/unit/core_composition_test: tests/unit/core_composition_test.cpp src/native/core_composition.cpp src/native/core_package.cpp src/native/appcore_elf.cpp src/native/core_driver.cpp src/native/sha256.cpp src/native/artifacts.cpp src/native/diagnostic.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/core_composition_test.cpp src/native/core_composition.cpp src/native/core_package.cpp src/native/appcore_elf.cpp src/native/core_driver.cpp src/native/sha256.cpp src/native/artifacts.cpp src/native/diagnostic.cpp src/daemon/json.cpp -o "$@"

$(BUILD_DIR)/tests/unit/media_data_test: tests/unit/media_data_test.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/media_data_test.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp -o "$@"

$(BUILD_DIR)/tests/unit/ata_disk_test: tests/unit/ata_disk_test.cpp src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/ata_disk_test.cpp src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp -o "$@"

$(BUILD_DIR)/tests/unit/atapi_cd_test: tests/unit/atapi_cd_test.cpp src/native/atapi_cd.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/atapi_cd_test.cpp src/native/atapi_cd.cpp -o "$@"

$(BUILD_DIR)/tests/unit/atapi_cd_service_test: tests/unit/atapi_cd_service_test.cpp src/native/atapi_cd_service.cpp src/native/atapi_cd.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/atapi_cd_service_test.cpp src/native/atapi_cd_service.cpp src/native/atapi_cd.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp -pthread -o "$@"

$(BUILD_DIR)/tests/unit/mpu401_test: tests/unit/mpu401_test.cpp src/native/mpu401.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/mpu401_test.cpp src/native/mpu401.cpp -o "$@"

$(BUILD_DIR)/tests/unit/mpu401_service_test: tests/unit/mpu401_service_test.cpp src/native/mpu401_service.cpp src/native/mpu401.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/mpu401_service_test.cpp src/native/mpu401_service.cpp src/native/mpu401.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp -pthread -o "$@"

$(BUILD_DIR)/tests/unit/mpu401_tsf_test: tests/unit/mpu401_tsf_test.cpp src/native/mpu401_tsf.cpp src/native/mpu401.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/mpu401_tsf_test.cpp src/native/mpu401_tsf.cpp src/native/mpu401.cpp -o "$@"

$(BUILD_DIR)/tests/unit/pc386_serial_test: tests/unit/pc386_serial_test.cpp src/native/pc386_serial.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/pc386_serial_test.cpp src/native/pc386_serial.cpp -o "$@"

$(BUILD_DIR)/tests/unit/pc386_serial_service_test: tests/unit/pc386_serial_service_test.cpp src/native/pc386_serial_service.cpp src/native/pc386_serial.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/pc386_serial_service_test.cpp src/native/pc386_serial_service.cpp src/native/pc386_serial.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp -pthread -o "$@"

$(BUILD_DIR)/tests/unit/pc386_net_test: tests/unit/pc386_net_test.cpp src/native/pc386_net.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/pc386_net_test.cpp src/native/pc386_net.cpp -o "$@"

$(BUILD_DIR)/tests/unit/pc386_net_service_test: tests/unit/pc386_net_service_test.cpp src/native/pc386_net_service.cpp src/native/pc386_net.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/pc386_net_service_test.cpp src/native/pc386_net_service.cpp src/native/pc386_net.cpp src/native/linux/menu_window.cpp src/native/diagnostic.cpp src/native/artifacts.cpp -pthread -o "$@"

$(BUILD_DIR)/tests/unit/core_data_test: tests/unit/core_data_test.cpp src/native/core_data.cpp src/native/sha256.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/core_data_test.cpp src/native/core_data.cpp src/native/sha256.cpp -o "$@"

$(BUILD_DIR)/tests/unit/de25_computer_test $(BUILD_DIR)/tests/unit/de25_dreamcast_test: $(BUILD_DIR)/tests/unit/%: tests/unit/%.cpp src/native/de25_computer.cpp src/native/de25_core_driver.cpp src/native/linux/de25_menu.cpp src/native/artifacts.cpp src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/fes_gp_test: tests/unit/fes_gp_test.cpp \
		tests/support/fake_mmio.cpp src/native/fes_gp.cpp src/native/artifacts.cpp src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/fes_gp_test.cpp \
		tests/support/fake_mmio.cpp src/native/fes_gp.cpp src/native/artifacts.cpp src/native/diagnostic.cpp -o "$@"

$(BUILD_DIR)/tests/unit/de25_pr_control_test: tests/unit/de25_pr_control_test.cpp \
		src/native/de25_pr_control.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/video_recipe_test: tests/unit/video_recipe_test.cpp \
		src/native/video_recipe.hpp src/native/video_recipe.cpp \
		src/native/adv7513.hpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/video_recipe_test.cpp \
		src/native/video_recipe.cpp -o "$@"

$(BUILD_DIR)/tests/unit/adv7513_test: tests/unit/adv7513_test.cpp \
		src/native/adv7513.hpp src/native/video_recipe.hpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/adv7513_test.cpp -o "$@"

$(BUILD_DIR)/tests/unit/i2c_test: tests/unit/i2c_test.cpp \
		src/native/linux/i2c.hpp src/native/linux/i2c.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) \
		tests/unit/i2c_test.cpp src/native/linux/i2c.cpp -o "$@"

$(BUILD_DIR)/tests/unit/input_test: tests/unit/input_test.cpp \
		tests/support/fake_input.cpp src/native/input.cpp \
		src/native/linux/input.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) \
		tests/unit/input_test.cpp tests/support/fake_input.cpp \
		src/native/input.cpp src/native/linux/input.cpp -o "$@"

$(BUILD_DIR)/tests/unit/video_test: tests/unit/video_test.cpp \
		tests/support/fake_i2c.cpp tests/support/capture_log.cpp \
		src/native/artifacts.cpp  \
		src/native/diagnostic.cpp \
		src/native/video_recipe.cpp \
		src/native/video.hpp src/native/video.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/video_test.cpp \
		tests/support/fake_i2c.cpp tests/support/capture_log.cpp \
		src/native/artifacts.cpp  \
		src/native/diagnostic.cpp \
		src/native/video_recipe.cpp \
		src/native/video.cpp  -o "$@"

$(BUILD_DIR)/tests/unit/fpga_manager_test: tests/unit/fpga_manager_test.cpp \
		tests/support/fake_mmio.cpp src/native/artifacts.cpp \
		src/native/diagnostic.cpp \
		src/native/linux/fpga_manager.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/fpga_manager_test.cpp \
		tests/support/fake_mmio.cpp src/native/artifacts.cpp \
		src/native/diagnostic.cpp \
		src/native/linux/fpga_manager.cpp -o "$@"

$(BUILD_DIR)/tests/unit/mmio_test: tests/unit/mmio_test.cpp \
		src/native/linux/mmio.cpp src/native/de25_pr_control.cpp \
		src/native/linux/de25_computer_mmio.hpp src/native/linux/de25_pr_mmio.hpp tests/support/de25_pr_endpoint.hpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) \
		$(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/window_driver_test: tests/unit/window_driver_test.cpp \
		src/native/linux/window_driver.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) \
		tests/unit/window_driver_test.cpp src/native/linux/window_driver.cpp -o "$@"

$(BUILD_DIR)/tests/unit/coherent_arena_driver_test: tests/unit/coherent_arena_driver_test.cpp \
		src/native/linux/coherent_arena_driver.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) \
		tests/unit/coherent_arena_driver_test.cpp src/native/linux/coherent_arena_driver.cpp -o "$@"

$(BUILD_DIR)/tests/unit/off_t_test: tests/unit/off_t_test.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) tests/unit/off_t_test.cpp -o "$@"

$(BUILD_DIR)/tests/unit/native_hardware_test: tests/unit/native_hardware_test.cpp \
		tests/support/capture_log.cpp tests/support/fake_input.cpp \
		tests/support/fake_mmio.cpp \
		src/native/artifacts.cpp src/native/core_package.cpp src/native/core_composition.cpp src/native/core_data.cpp src/native/media_data.cpp src/native/ata_disk.cpp src/native/atapi_cd.cpp src/native/atapi_cd_service.cpp src/native/mpu401.cpp src/native/mpu401_service.cpp src/native/mpu401_tsf.cpp src/native/pc386_serial.cpp src/native/pc386_serial_service.cpp src/native/pc386_net.cpp src/native/pc386_net_service.cpp src/native/sha256.cpp \
		src/native/core_driver.cpp  src/native/input.cpp \
		src/native/fes_gp.cpp src/native/menu_display.cpp src/native/diagnostic.cpp \
		src/native/video_recipe.cpp src/native/video.cpp \
		src/native/hardware.cpp  src/native/de25_ata_paged.cpp src/native/de25_nds_loader.cpp src/native/de25_model3_loader.cpp src/native/de25_hps_window.cpp src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp src/native/linux/menu_window.cpp \
		src/linux/production_hardware.cpp src/native/mister_cartridge.cpp src/native/mister_pce_cd.cpp src/native/raw_cd_file.cpp src/native/mister_megacd.cpp src/native/mister_sd.cpp src/native/mister_keyboard.cpp src/native/mister_psx.cpp src/native/linux/spi.cpp src/native/de25_core_driver.cpp src/native/de25_mister_shell.cpp src/native/mister_arcade.cpp src/native/mister_neogeo.cpp src/native/mister_n64.cpp src/native/de25_computer.cpp src/native/de25_pr_control.cpp src/native/de25_hdmi_pr_shell.cpp src/native/de25_hdmi_pr_shell_session.cpp src/native/linux/de25_fpga_manager.cpp src/native/linux/de25_menu.cpp \
		src/native/linux/mmio.cpp src/native/linux/fpga_manager.cpp \
		src/native/linux/i2c.cpp src/native/linux/input.cpp src/native/linux/window_driver.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES)
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) \
		-DMISTER_RUNTIME_IDLE_RBF=\"/definitely-missing/libmister-runtime/idle.rbf\" \
		tests/unit/native_hardware_test.cpp \
		tests/support/capture_log.cpp tests/support/fake_input.cpp \
		tests/support/fake_mmio.cpp \
		src/native/artifacts.cpp src/native/core_package.cpp src/native/core_composition.cpp src/native/core_data.cpp src/native/media_data.cpp src/native/ata_disk.cpp src/native/atapi_cd.cpp src/native/atapi_cd_service.cpp src/native/mpu401.cpp src/native/mpu401_service.cpp src/native/mpu401_tsf.cpp src/native/pc386_serial.cpp src/native/pc386_serial_service.cpp src/native/pc386_net.cpp src/native/pc386_net_service.cpp src/native/sha256.cpp \
		src/native/core_driver.cpp  src/native/input.cpp \
		src/native/fes_gp.cpp src/native/menu_display.cpp src/native/diagnostic.cpp \
		src/native/video_recipe.cpp src/native/video.cpp \
		src/native/hardware.cpp  src/native/de25_ata_paged.cpp src/native/de25_nds_loader.cpp src/native/de25_model3_loader.cpp src/native/de25_hps_window.cpp src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp src/native/linux/menu_window.cpp \
		src/linux/production_hardware.cpp src/native/mister_cartridge.cpp src/native/mister_pce_cd.cpp src/native/raw_cd_file.cpp src/native/mister_megacd.cpp src/native/mister_sd.cpp src/native/mister_keyboard.cpp src/native/mister_psx.cpp src/native/linux/spi.cpp src/native/de25_core_driver.cpp src/native/de25_mister_shell.cpp src/native/mister_arcade.cpp src/native/mister_neogeo.cpp src/native/mister_n64.cpp src/native/de25_computer.cpp src/native/de25_pr_control.cpp src/native/de25_hdmi_pr_shell.cpp src/native/de25_hdmi_pr_shell_session.cpp src/native/linux/de25_fpga_manager.cpp src/native/linux/de25_menu.cpp \
		src/native/linux/mmio.cpp src/native/linux/fpga_manager.cpp \
		src/native/linux/i2c.cpp src/native/linux/input.cpp src/native/linux/window_driver.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES) \
		 -o "$@"

$(BUILD_DIR)/tests/unit/production_hardware_test: tests/unit/production_hardware_test.cpp \
		src/linux/production_hardware.cpp \
		$(filter-out $(BUILD_DIR)/src/linux/production_hardware.o,$(LIB_OBJECTS))
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) \
		$(filter %.cpp %.o,$^) -o "$@"

$(BUILD_DIR)/tests/unit/protocol_test: tests/unit/protocol_test.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES)  src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp \
		src/native/core_package.cpp src/native/artifacts.cpp src/native/sha256.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp \
		src/native/diagnostic.cpp src/native/pc386_serial.cpp src/native/pc386_net.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) tests/unit/protocol_test.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES)  src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp \
		src/native/core_package.cpp src/native/artifacts.cpp src/native/sha256.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp \
		src/native/diagnostic.cpp src/native/pc386_serial.cpp src/native/pc386_net.cpp -o "$@"

$(BUILD_DIR)/tests/integration/daemon_server_test: \
		tests/integration/daemon_server_test.cpp \
		tests/support/fake_hardware.cpp \
		src/daemon/controller.cpp src/daemon/server.cpp src/daemon/menu_frame_transport.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES) \
		src/linux/stderr_log.cpp  src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp \
		src/native/diagnostic.cpp src/native/pc386_serial.cpp src/native/pc386_net.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) \
		-DMISTER_MENU_PATTERN_CLIENT=\"$(abspath $(BUILD_DIR))/tools/menu-pattern-client\" \
		tests/integration/daemon_server_test.cpp \
		tests/support/fake_hardware.cpp \
		src/daemon/controller.cpp src/daemon/server.cpp src/daemon/menu_frame_transport.cpp \
		src/daemon/json.cpp $(PROTOCOL_SOURCES) \
		src/linux/stderr_log.cpp  src/runtime.cpp src/linux/cpu_hdmi.cpp src/linux/appcore_host.cpp src/native/appcore_elf.cpp src/native/linux/coherent_arena_driver.cpp src/linux/native_capture.cpp src/linux/audio_tap.cpp \
		src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp \
		src/native/diagnostic.cpp src/native/pc386_serial.cpp src/native/pc386_net.cpp -o "$@"

$(TEST_BINS): $(TEST_HEADERS)

run-tests: $(TEST_BINS)
	@set -euo pipefail; \
	for test_binary in $(TEST_BINS); do \
		"$$test_binary"; \
	done

active-tree-test: all
	@tests/active_tree_test.sh "$(CURDIR)"

hardware-support-truth-test:
	@tests/hardware_support_truth_test.sh "$(CURDIR)"

incremental-build-test: run-tests
	@tests/incremental_build_test.sh "$(CURDIR)" $(TEST_BINS)

version-build-test: run-tests
	@tests/version_build_test.sh "$(CURDIR)"

test-routine: run-tests
	@tests/incremental_build_test.sh --check-only "$(CURDIR)" $(TEST_BINS)
	@tests/version_build_test.sh "$(CURDIR)"
	@$(MAKE) active-tree-test
	@$(MAKE) archive-audit
	@$(MAKE) hardware-support-truth-test

test: incremental-build-test
	@tests/version_build_test.sh "$(CURDIR)"
	@$(MAKE) active-tree-test
	@$(MAKE) archive-audit
	@$(MAKE) hardware-support-truth-test

sanitize:
	@$(MAKE) BUILD_DIR="$(BUILD_DIR)/sanitize" \
		CXXFLAGS="$(CXXFLAGS) -fsanitize=address,undefined -fno-omit-frame-pointer" \
		run-tests

tsan:
	@$(MAKE) BUILD_DIR="$(BUILD_DIR)/tsan" \
		CXXFLAGS="$(CXXFLAGS) -fsanitize=thread -fno-omit-frame-pointer" \
		"$(BUILD_DIR)/tsan/tests/unit/input_test" \
		"$(BUILD_DIR)/tsan/tests/unit/runtime_test" \
		"$(BUILD_DIR)/tsan/tests/unit/cpu_hdmi_test" \
		"$(BUILD_DIR)/tsan/tests/integration/daemon_server_test"
	@"$(BUILD_DIR)/tsan/tests/unit/input_test"
	@"$(BUILD_DIR)/tsan/tests/unit/runtime_test"
	@"$(BUILD_DIR)/tsan/tests/unit/cpu_hdmi_test"
	@"$(BUILD_DIR)/tsan/tests/integration/daemon_server_test"

archive-audit: $(ARCHIVE)
	@set -euo pipefail; \
	expected_members="$$(printf '%s\n' $(notdir $(LIB_OBJECTS)) | LC_ALL=C sort)"; \
	actual_members="$$(ar t "$(ARCHIVE)" | grep -v '^__\.SYMDEF' | LC_ALL=C sort)"; \
	[[ "$$actual_members" == "$$expected_members" ]] || { \
		echo "archive members differ from the production object list" >&2; \
		diff -u <(printf '%s\n' "$$expected_members") \
			<(printf '%s\n' "$$actual_members") >&2 || true; \
		exit 1; \
	}; \
	duplicate_members="$$(ar t "$(ARCHIVE)" | grep -v '^__\.SYMDEF' | LC_ALL=C sort | uniq -d)"; \
	[[ -z "$$duplicate_members" ]] || { \
		echo "archive contains duplicate members" >&2; \
		printf '%s\n' "$$duplicate_members" >&2; \
		exit 1; \
	}; \
	expected_count="$$(printf '%s\n' "$$expected_members" | sed '/^$$/d' | wc -l | tr -d ' ')"; \
	member_count="$$(printf '%s\n' "$$actual_members" | sed '/^$$/d' | wc -l | tr -d ' ')"; \
	[[ "$$member_count" -gt 0 && "$$member_count" == "$$expected_count" ]] || { \
		echo "canonical archive must contain all $$expected_count production members (found $$member_count)" >&2; \
		exit 1; \
	}; \
	archive_list="$$(find "$(BUILD_DIR)" -maxdepth 1 -type f -name '*.a' | sed 's|^.*/||' | LC_ALL=C sort)"; \
	[[ "$$archive_list" == "libmister-runtime.a" ]] || { \
		echo "canonical build did not produce exactly one archive" >&2; \
		printf '%s\n' "$$archive_list" >&2; \
		exit 1; \
	}; \
	object_members="$$(printf '%s\n' $(notdir $(LIB_OBJECTS)) | LC_ALL=C sort)"; \
	[[ "$$actual_members" == "$$object_members" ]] || { \
		echo "archive members differ from production objects" >&2; \
		exit 1; \
	}; \
	for required in runtime.o cpu_hdmi.o native_capture.o artifacts.o core_composition.o core_data.o media_data.o core_package.o core_driver.o fes_gp.o de25_ata_paged.o de25_nds_loader.o de25_model3_loader.o de25_computer.o de25_hps_window.o de25_core_driver.o de25_mister_shell.o de25_fpga_manager.o de25_menu.o de25_pr_control.o de25_hdmi_pr_shell.o de25_hdmi_pr_shell_session.o json.o \
		diagnostic.o sha256.o input.o hardware.o \
		fpga_manager.o mmio.o production_hardware.o video_recipe.o \
		video.o i2c.o linux_input.o mister_pce_cd.o raw_cd_file.o mister_megacd.o mister_sd.o mister_keyboard.o mister_psx.o mister_arcade.o mister_neogeo.o mister_n64.o; do \
		grep -Fx "$$required" <<<"$$actual_members" >/dev/null || { \
			echo "archive omits required native member: $$required" >&2; \
			exit 1; \
		}; \
	done; \
	compiled_sources=""; \
	while IFS= read -r object; do \
		relative_object=$${object#"$(BUILD_DIR)/"}; \
		if [[ "$$relative_object" == "src/native/linux/linux_input.o" ]]; then \
			source="src/native/linux/input.cpp"; \
		else source="$${relative_object%.o}.cpp"; fi; \
		[[ -f "$$source" ]] || { echo "object has no production source: $$relative_object" >&2; exit 1; }; \
		case "$$source" in \
			src/runtime.cpp|src/linux/cpu_hdmi.cpp|src/linux/appcore_host.cpp|src/linux/native_capture.cpp|src/linux/audio_tap.cpp|src/daemon/json.cpp|src/native/artifacts.cpp|src/native/appcore_elf.cpp|src/native/core_package.cpp|src/native/core_composition.cpp|src/native/core_data.cpp|src/native/media_data.cpp|src/native/ata_disk.cpp|src/native/atapi_cd.cpp|src/native/atapi_cd_service.cpp|src/native/mpu401.cpp|src/native/mpu401_service.cpp|src/native/mpu401_tsf.cpp|src/native/pc386_serial.cpp|src/native/pc386_serial_service.cpp|src/native/pc386_net.cpp|src/native/pc386_net_service.cpp|src/native/mister_cartridge.cpp|src/native/mister_pce_cd.cpp|src/native/raw_cd_file.cpp|src/native/mister_megacd.cpp|src/native/mister_sd.cpp|src/native/mister_keyboard.cpp|src/native/mister_psx.cpp|src/native/linux/spi.cpp|src/native/core_driver.cpp|src/native/fes_gp.cpp|src/native/de25_ata_paged.cpp|src/native/de25_nds_loader.cpp|src/native/de25_model3_loader.cpp|src/native/de25_computer.cpp|src/native/de25_hps_window.cpp|src/native/de25_core_driver.cpp|src/native/de25_mister_shell.cpp|src/native/mister_arcade.cpp|src/native/mister_neogeo.cpp|src/native/mister_n64.cpp|src/native/de25_pr_control.cpp|src/native/de25_hdmi_pr_shell.cpp|src/native/de25_hdmi_pr_shell_session.cpp|src/native/menu_display.cpp|src/native/linux/menu_window.cpp|src/native/linux/de25_menu.cpp|src/native/diagnostic.cpp|src/native/sha256.cpp|src/native/input.cpp|src/native/video_recipe.cpp|src/native/video.cpp|src/native/hardware.cpp|src/native/linux/de25_fpga_manager.cpp|src/native/linux/fpga_manager.cpp|src/native/linux/i2c.cpp|src/native/linux/input.cpp|src/native/linux/mmio.cpp|src/native/linux/window_driver.cpp|src/native/linux/coherent_arena_driver.cpp|src/linux/production_hardware.cpp) ;; \
			*) echo "archive contains non-production source: $$source" >&2; exit 1 ;; \
		esac; \
		compiled_sources+="$$source"$$'\n'; \
	done < <(printf '%s\n' $(LIB_OBJECTS) | LC_ALL=C sort); \
	raw_owners="$$(while IFS= read -r object; do \
		if $(NM) -u "$$object" | grep -E '(^|[[:space:]])_?(close|ioctl|mmap|munmap|open|open64|openat|pread|pread64|pwrite|pwrite64)(@.*)?$$' >/dev/null; then \
			printf '%s\n' "$${object#"$(BUILD_DIR)/"}"; \
		fi; \
	done < <(printf '%s\n' $(LIB_OBJECTS) | LC_ALL=C sort))"; \
	expected_raw_owners=$$'src/linux/appcore_host.o\nsrc/linux/audio_tap.o\nsrc/linux/cpu_hdmi.o\nsrc/linux/native_capture.o\nsrc/native/artifacts.o\nsrc/native/ata_disk.o\nsrc/native/atapi_cd.o\nsrc/native/core_composition.o\nsrc/native/core_data.o\nsrc/native/core_package.o\nsrc/native/de25_core_driver.o\nsrc/native/de25_hdmi_pr_shell.o\nsrc/native/de25_mister_shell.o\nsrc/native/de25_model3_loader.o\nsrc/native/de25_nds_loader.o\nsrc/native/diagnostic.o\nsrc/native/hardware.o\nsrc/native/linux/coherent_arena_driver.o\nsrc/native/linux/de25_fpga_manager.o\nsrc/native/linux/de25_menu.o\nsrc/native/linux/fpga_manager.o\nsrc/native/linux/i2c.o\nsrc/native/linux/linux_input.o\nsrc/native/linux/menu_window.o\nsrc/native/linux/mmio.o\nsrc/native/linux/window_driver.o\nsrc/native/media_data.o\nsrc/native/mister_neogeo.o\nsrc/native/pc386_net_service.o\nsrc/native/pc386_serial_service.o\nsrc/native/raw_cd_file.o'; \
	if ! $(CXX) -dM -E -x c++ /dev/null | grep -Fx '#define __linux__ 1' >/dev/null; then \
		expected_raw_owners="$$(printf '%s\n' "$$expected_raw_owners" | grep -Fxv -e 'src/native/linux/de25_menu.o' -e 'src/linux/appcore_host.o' -e 'src/linux/cpu_hdmi.o' -e 'src/linux/native_capture.o' -e 'src/linux/audio_tap.o')"; \
	fi; \
	[[ "$$raw_owners" == "$$expected_raw_owners" ]] || { \
		echo "raw I/O ownership differs from the canonical native boundary" >&2; \
		diff -u <(printf '%s\n' "$$expected_raw_owners") \
			<(printf '%s\n' "$$raw_owners") >&2 || true; \
		exit 1; \
	}; \
	undefined_symbols="$$( $(NM) -u "$(ARCHIVE)" | $(CXXFILT) )"; \
	if grep -E '(^|[^[:alnum:]_])(fpga_load_rbf|user_io_|video_mode_adjust|scheduler_|offload_|reboot|reexec|execl|system)($$|[^[:alnum:]_])' \
		<<<"$$undefined_symbols" >/dev/null; then \
		echo "archive references superseded mutation authority" >&2; \
		exit 1; \
	fi; \
	if $(NM) -g "$(ARCHIVE)" | $(CXXFILT) | \
		grep -E 'LinuxFramebufferTestOperations|LinuxMmioTestOperations|LinuxI2cTestOperations|LinuxInputTestOperations|FakeHardware|FakeMmio|FakeSpi|FakeI2c|FakeInput|CartProfile|BiosProfile|mister_test' >/dev/null; then \
		echo "archive exports test-only hardware or profile symbols" >&2; \
		exit 1; \
	fi; \
	grep -F 'src/native/artifacts.hpp' "$(BUILD_DIR)/src/native/hardware.d" >/dev/null || { \
		echo "native hardware dependency closure omits artifacts" >&2; \
		exit 1; \
	}; \
	grep -F 'src/native/video.hpp' "$(BUILD_DIR)/src/native/hardware.d" >/dev/null || { \
		echo "native hardware dependency closure omits video" >&2; \
		exit 1; \
	}; \
	for header in src/native/video_recipe.hpp src/native/adv7513.hpp \
		src/native/linux/i2c.hpp; do \
		grep -F "$$header" "$(BUILD_DIR)/src/native/video.d" >/dev/null || { \
			echo "video dependency closure omits $$header" >&2; \
			exit 1; \
		}; \
	done; \
	grep -F 'src/native/adv7513.hpp' "$(BUILD_DIR)/src/native/video_recipe.d" \
		>/dev/null || { \
		echo "video recipe dependency closure omits adv7513" >&2; \
		exit 1; \
	}; \
	for header in src/native/fes_gp.hpp src/native/linux/i2c.hpp src/native/video.hpp \
		src/native/video_recipe.hpp; do \
		grep -F "$$header" "$(BUILD_DIR)/src/linux/production_hardware.d" >/dev/null || { \
			echo "production hardware dependency closure omits $$header" >&2; \
			exit 1; \
		}; \
	done; \
	grep -F 'src/native/generated/de10_nano.hpp' "$(BUILD_DIR)/src/native/linux/fpga_manager.d" \
		>/dev/null || { \
		echo "FPGA manager dependency closure omits generated de10_nano" >&2; \
		exit 1; \
	}; \
	true


target:
	$(MAKE) BUILD_DIR=build/target CXX="$(TARGET_CXX)" \
		AR="$(TARGET_AR)" all

clean:
	rm -rf -- "$(BUILD_DIR)"

-include $(DEPENDENCIES) $(BUILD_DIR)/tools/menu-pattern-client.d

$(BUILD_DIR)/tests/unit/menu_display_test: tests/unit/menu_display_test.cpp src/native/menu_display.cpp src/native/fes_gp.cpp src/native/artifacts.cpp src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_menu_test: tools/de25_menu_frame.hpp
$(BUILD_DIR)/tests/unit/de25_menu_test: tests/unit/de25_menu_test.cpp src/native/linux/de25_menu.cpp src/native/de25_core_driver.cpp src/native/de25_computer.cpp src/native/artifacts.cpp src/native/diagnostic.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_ata_paged_test: tests/unit/de25_ata_paged_test.cpp src/native/de25_ata_paged.cpp src/native/ata_disk.cpp src/native/media_data.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_nds_stream_test: tests/unit/de25_nds_stream_test.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_nds_test: tests/unit/de25_nds_test.cpp src/native/de25_nds_loader.cpp \
		src/native/core_data.cpp src/native/sha256.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_model3_test: tests/unit/de25_model3_test.cpp src/native/de25_model3_loader.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_hps_window_test: tests/unit/de25_hps_window_test.cpp src/native/de25_hps_window.cpp src/native/linux/menu_window.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/menu_window_test: tests/unit/menu_window_test.cpp src/native/linux/menu_window.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_fpga_manager_test: tests/unit/de25_fpga_manager_test.cpp tests/support/de25_pr_endpoint.hpp src/native/de25_pr_control.cpp src/native/linux/de25_fpga_manager.cpp src/native/linux/mmio.cpp src/native/linux/de25_menu.cpp src/native/core_package.cpp src/native/appcore_elf.cpp src/native/artifacts.cpp src/native/diagnostic.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_hdmi_pr_shell_test: tests/unit/de25_hdmi_pr_shell_test.cpp tests/support/de25_pr_endpoint.hpp src/native/de25_hdmi_pr_shell.cpp src/native/de25_hdmi_pr_shell_session.cpp src/native/de25_pr_control.cpp src/native/de25_hps_window.cpp src/native/fes_gp.cpp src/native/linux/de25_fpga_manager.cpp src/native/linux/de25_menu.cpp src/native/linux/menu_window.cpp src/native/linux/mmio.cpp src/native/core_package.cpp src/native/appcore_elf.cpp src/native/artifacts.cpp src/native/diagnostic.cpp src/native/sha256.cpp src/daemon/json.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) -DMISTER_RUNTIME_TESTING $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

# Flag changes invalidate production objects and directly compiled tests.
# Matching flags have no phony prerequisite, so incremental `make -q` works.
# Concurrent configurations must use separate BUILD_DIRs.
$(LIB_OBJECTS) $(DAEMON_OBJECTS) $(TEST_BINS): $(FEATURE_INPUT)

$(BUILD_DIR)/tests/unit/spi_test: tests/unit/spi_test.cpp tests/support/fake_mmio.cpp src/native/linux/spi.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/de25_mister_shell_test: tests/unit/de25_mister_shell_test.cpp tests/support/fake_mmio.cpp src/native/de25_mister_shell.cpp src/native/mister_arcade.cpp src/native/mister_neogeo.cpp src/native/mister_n64.cpp src/native/mister_sd.cpp src/native/mister_keyboard.cpp src/native/mister_psx.cpp src/native/raw_cd_file.cpp src/native/diagnostic.cpp src/native/sha256.cpp src/native/mister_megacd.cpp src/native/mister_pce_cd.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/mister_psx_test: tests/unit/mister_psx_test.cpp src/native/mister_sd.cpp src/native/mister_psx.cpp src/native/raw_cd_file.cpp src/native/sha256.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"

$(BUILD_DIR)/tests/unit/megadrive_test: tests/unit/megadrive_test.cpp src/native/mister_cartridge.cpp src/native/mister_pce_cd.cpp src/native/raw_cd_file.cpp src/native/mister_megacd.cpp src/native/video_recipe.cpp src/native/diagnostic.cpp src/native/sha256.cpp src/native/mister_sd.cpp
	@mkdir -p "$(dir $@)"
	$(CXX) $(TEST_CPPFLAGS) $(CXXFLAGS) $(filter %.cpp,$^) -o "$@"
