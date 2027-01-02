"""Check generated consumers and copied core source pins without editing them."""
from pathlib import Path
import re
import subprocess
import tempfile
from environment import build_environment

GENERATED = (
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_pr_control.yaml', 'misteross', 'boards/de25nano/link-proof/generated/fes_de25_pr_control.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_pr_control.yaml', 'misteross', 'boards/de25nano/link-proof/generated/fes_de25_pr_control.hpp'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_pr_control.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_pr_control.hpp'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_pr_control.yaml', 'FES', 'platform/embedded/firmware/generated/fes_de25_pr_control.h'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_pr_control.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_pr_control.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_ramtest.yaml', 'misteross', 'boards/de25nano/ramtest/generated/fes_de25_ramtest.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_ramtest.yaml', 'misteross', 'boards/de25nano/ramtest/generated/fes_de25_ramtest.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_computer.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_de25_computer.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_computer.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_computer.hpp'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_computer.yaml', 'FogCast', 'protocol/internal/generated/fes_de25_computer.go'),
    ('emit-verilog', 'packages/abi/fes_mister_shell.yaml', 'misteross', 'boards/de25nano/mister_shell/generated/fes_mister_shell.vh'),
    ('emit-cpp', 'packages/abi/fes_mister_shell.yaml', 'libmister-runtime', 'src/native/generated/fes_mister_shell.hpp'),
    ('emit-c', 'packages/abi/fes_mister_shell.yaml', 'FES', 'platform/embedded/firmware/generated/fes_mister_shell.h'),
    ('emit-go', 'packages/abi/fes_mister_shell.yaml', 'FES', 'platform/de25runtime/generated/fes_mister_shell.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_firmware_upload.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_firmware_upload.yaml', 'libmister-runtime', 'src/native/generated/fes_firmware_upload.hpp'),
    ('emit-go', 'packages/fabric/fes_fabric_firmware_upload.yaml', 'FES', 'platform/de25runtime/generated/fes_firmware_upload.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_scanout.yaml', 'misteross', 'boards/de25nano/scanout/generated/fes_de25_scanout.vh'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_hps_window.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_de25_hps_window.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_hps_window.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_hps_window.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_de25_coherent_arena.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_coherent_arena.hpp'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'FES', 'image/kernel/fes-de25-coherent/generated/fes_de25_coherent_arena.h'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'FES', 'platform/embedded/firmware/generated/fes_de25_coherent_arena.h'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_coherent_arena.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_coherent_arena.yaml', 'FogCast', 'corepackage/internal/generated/fes_de25_coherent_arena.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_ata_paged.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_de25_ata_paged.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_ata_paged.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_ata_paged.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_pc386_atapi_cd.yaml', 'misteross', 'cores/fes-common/generated/fes_pc386_atapi_cd.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_pc386_atapi_cd.yaml', 'libmister-runtime', 'src/native/generated/fes_pc386_atapi_cd.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_save_memory.yaml', 'misteross', 'cores/fes-common/generated/fes_de25_save_memory.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_save_memory.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_save_memory.hpp'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_save_memory.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_save_memory.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_pc386_mpu401.yaml', 'misteross', 'cores/fes-common/generated/fes_pc386_mpu401.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_pc386_mpu401.yaml', 'libmister-runtime', 'src/native/generated/fes_pc386_mpu401.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_pc386_net.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_pc386_net.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_pc386_net.yaml', 'libmister-runtime', 'src/native/generated/fes_pc386_net.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_pc386_serial.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_pc386_serial.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_pc386_serial.yaml', 'libmister-runtime', 'src/native/generated/fes_pc386_serial.hpp'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_model3_loader.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_model3_loader.hpp'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_model3_loader.yaml', 'FogCast', 'protocol/internal/generated/fes_de25_model3_loader.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_nds_loader.yaml', 'misteross', 'boards/de25nano/shared-rtl/generated/fes_de25_nds_loader.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_nds_loader.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_nds_loader.hpp'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_nds_loader.yaml', 'FogCast', 'protocol/internal/generated/fes_de25_nds_loader.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_ata_paged.yaml', 'FogCast', 'protocol/internal/generated/fes_de25_ata_paged.go'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_scanout.yaml', 'misteross', 'boards/de25nano/scanout/generated/fes_de25_scanout.h'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_scanout.yaml', 'FES', 'image/kernel/de25-dma/generated/fes_de25_scanout.h'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_hps_window.yaml', 'FES', 'image/kernel/de25-dma/generated/fes_de25_hps_window.h'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_hps_window.yaml', 'FES', 'platform/embedded/firmware/generated/fes_de25_hps_window.h'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_hps_window.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_hps_window.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_ata_paged.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_ata_paged.go'),
    ('emit-go', 'packages/fabric/fes_fabric_pc386_atapi_cd.yaml', 'FES', 'platform/de25runtime/generated/fes_pc386_atapi_cd.go'),
    ('emit-go', 'packages/fabric/fes_fabric_pc386_mpu401.yaml', 'FES', 'platform/de25runtime/generated/fes_pc386_mpu401.go'),
    ('emit-go', 'packages/fabric/fes_fabric_pc386_net.yaml', 'FES', 'platform/de25runtime/generated/fes_pc386_net.go'),
    ('emit-go', 'packages/fabric/fes_fabric_pc386_serial.yaml', 'FES', 'platform/de25runtime/generated/fes_pc386_serial.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_model3_loader.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_model3_loader.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_nds_loader.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_nds_loader.go'),
    ('emit-go', 'packages/programming/de25_nano.yaml', 'FES', 'platform/de25runtime/runtimeadmission/de25generated/de25_nano_programming.go'),
    ('emit-go', 'packages/fabric/fes_fabric_de25_scanout.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_scanout.go'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_scanout.yaml', 'libmister-runtime', 'src/native/generated/fes_de25_scanout.hpp'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_tape.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_tape.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_tape.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_tape.go'),
    ('emit-go', 'packages/abi/fes_simple_game.yaml', 'FES', 'platform/de25runtime/runtimeadmission/generated/fes_simple_game.go'),
    ('emit-go', 'packages/abi/fes_simple_computer.yaml', 'FES', 'platform/de25runtime/runtimeadmission/generated/fes_simple_computer.go'),
    ('emit-go', 'packages/abi/fes_application.yaml', 'FES', 'platform/de25runtime/runtimeadmission/generated/fes_application.go'),
    ('emit-go', 'packages/programming/de10_nano.yaml', 'FES', 'platform/de25runtime/runtimeadmission/generated/de10_nano.go'),
    ('emit-go', 'packages/programming/de25_embedded.yaml', 'FES', 'platform/de25runtime/runtimeadmission/embeddedgenerated/programming.go'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_computer.yaml', 'FES', 'platform/de25runtime/generated/fes_de25_computer.go'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_computer.yaml', 'FES', 'platform/embedded/firmware/generated/fes_de25_computer.h'),
    ('emit-verilog', 'packages/fabric/fes_fabric_embedded_computer.yaml', 'misteross', 'prototypes/de25_board_control/generated/fes_de25_computer.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_embedded_computer.yaml', 'misteross', 'prototypes/de25_board_control/generated/fes_de25_computer.hpp'),
    ('emit-go', 'packages/abi/fes_computer.yaml', 'FES', 'platform/de25runtime/generated/fes_computer.go'),
    ('emit-c', 'packages/abi/fes_computer.yaml', 'FES', 'platform/embedded/firmware/generated/fes_computer.h'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_c64_scope.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_c64_scope.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_c64_scope.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_c64_scope.go'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_mac.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_mac.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_mac.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_mac.go'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_usb.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_usb.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_usb.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_usb.go'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_sd.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_sd.h'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_rom.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_rom.h'),
    ('emit-verilog', 'packages/fabric/fes_fabric_embedded_rom.yaml', 'misteross', 'prototypes/de25_board_control/generated/fes_embedded_rom.vh'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_sd.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_sd.go'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_bridges.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_bridges.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_bridges.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_bridges.go'),
    ('emit-verilog', 'packages/fabric/fes_fabric_embedded_control.yaml', 'misteross', 'cores/fes-common/generated/fes_embedded_control.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_embedded_control.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_control.hpp'),
    ('emit-c', 'packages/fabric/fes_fabric_embedded_control.yaml', 'FES', 'platform/embedded/firmware/generated/fes_embedded_control.h'),
    ('emit-go', 'packages/fabric/fes_fabric_embedded_control.yaml', 'FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_control.go'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_ddr_probe.yaml', 'FES', 'image/kernel/de25-dma/generated/fes_de25_ddr_probe.h'),
    ('emit-c', 'packages/fabric/fes_fabric_de25_ddr_probe.yaml', 'FES', 'platform/embedded/firmware/generated/fes_de25_ddr_probe.h'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_ddr_probe.yaml', 'misteross', 'boards/de25nano/hps/generated/fes_de25_ddr_probe.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_ddr_probe.yaml', 'misteross', 'boards/de25nano/hps/generated/fes_de25_ddr_probe.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_de25_hps_mailbox.yaml', 'misteross', 'boards/de25nano/hps/generated/fes_de25_mailbox.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_de25_hps_mailbox.yaml', 'misteross', 'boards/de25nano/hps/generated/fes_de25_mailbox.hpp'),
    ('emit-verilog', 'packages/fabric/fes_fabric_video_raster_rgb888.yaml', 'misteross', 'cores/fes-common/generated/fes_video_part.vh'),
    ('emit-verilog', 'packages/fabric/fes_fabric_atari_st_bus.yaml', 'misteross', 'cores/fes-common/generated/fes_atari_st_bus.vh'),
    ('emit-verilog', 'packages/fabric/fes_fabric_pcxt_isa.yaml', 'misteross', 'cores/fes-common/generated/fes_pcxt_isa.vh'),
    ('emit-verilog', 'packages/fabric/fes_fabric_video_display_plane.yaml', 'misteross', 'cores/fes-common/generated/fes_display_plane.vh'),
    ('emit-cpp', 'packages/fabric/fes_fabric_video_display_plane.yaml', 'libmister-runtime', 'src/native/generated/fes_display_plane.hpp'),
    ('emit-cpp', 'packages/platform/de10_nano.yaml', 'libmister-runtime', 'src/native/generated/de10_nano.hpp'),
    ('emit-cpp', 'packages/abi/fes_simple_game.yaml', 'libmister-runtime', 'src/native/generated/fes_gp.hpp'),
    ('emit-cpp', 'packages/abi/fes_application.yaml', 'libmister-runtime', 'src/native/generated/fes_application.hpp'),
    ('emit-verilog', 'packages/abi/fes_application.yaml', 'misteross', 'cores/fes-common/generated/fes_application.vh'),
    ('emit-verilog', 'packages/abi/fes_simple_game.yaml', 'misteross', 'cores/fes-pong/generated/fes_gp.vh'),
    ('emit-cpp', 'packages/abi/fes_simple_computer.yaml', 'libmister-runtime', 'src/native/generated/fes_simple_computer.hpp'),
    ('emit-go', 'packages/abi/fes_simple_computer.yaml', 'FogCast', 'protocol/internal/generated/fes_simple_computer.go'),
    ('emit-cpp', 'packages/programming/de10_nano.yaml', 'libmister-runtime', 'src/native/generated/de10_nano_programming.hpp'),
    ('emit-cpp', 'packages/programming/de25_nano.yaml', 'libmister-runtime', 'src/native/generated/de25_nano_programming.hpp'),
    ('emit-cpp', 'packages/abi/fes_computer.yaml', 'libmister-runtime', 'src/native/generated/fes_computer.hpp'),
    ('emit-go', 'packages/abi/fes_computer.yaml', 'FogCast', 'protocol/internal/generated/fes_computer.go'),
    ('emit-go', 'packages/abi/fes_computer.yaml', 'FogCast', 'corepackage/internal/generated/fes_computer.go'),
    ('emit-verilog', 'packages/abi/fes_computer.yaml', 'misteross', 'cores/fes-common/generated/fes_computer.vh'),
    ('emit-cpp', 'packages/abi/fes_core.yaml', 'libmister-runtime', 'src/native/generated/fes_core.hpp'),
    ('emit-go', 'packages/abi/fes_core.yaml', 'FogCast', 'protocol/internal/generated/fes_core.go'),
    ('emit-go', 'packages/abi/fes_core.yaml', 'FogCast', 'corepackage/internal/generated/fes_core.go'),
    ('emit-go', 'packages/abi/fes_core.yaml', 'FES', 'platform/de25runtime/generated/fes_core.go'),
    ('emit-go', 'packages/abi/fes_core.yaml', 'FES', 'platform/de25runtime/runtimeadmission/generated/fes_core.go'),
    ('emit-c', 'packages/abi/fes_core.yaml', 'FES', 'platform/embedded/firmware/generated/fes_core.h'),
    ('emit-verilog', 'packages/abi/fes_core.yaml', 'misteross', 'cores/fes-common/generated/fes_core.vh'),
)
COPIED_TREES = (
    ('testdata/core-bundle-v2', 'FogCast', 'corepackage/testdata/core-bundle-v2'),
    ('testdata/core-bundle-v2', 'libmister-runtime', 'tests/fixtures/core-bundle-v2'),
    ('testdata/core-bundle-v2', 'misteross', 'tests/fixtures/core-bundle-v2'),
    ('testdata/core-bundle-v3', 'FogCast', 'corepackage/testdata/core-bundle-v3'),
    ('testdata/core-bundle-v3', 'libmister-runtime', 'tests/fixtures/core-bundle-v3'),
    ('testdata/core-bundle-v3', 'misteross', 'tests/fixtures/core-bundle-v3'),
    ('testdata/core-bundle-v4', 'FogCast', 'corepackage/testdata/core-bundle-v4'),
    ('testdata/core-bundle-v4', 'libmister-runtime', 'tests/fixtures/core-bundle-v4'),
    ('testdata/core-bundle-v4', 'misteross', 'tests/fixtures/core-bundle-v4'),
    ('testdata/core-bundle-v5', 'FogCast', 'corepackage/testdata/core-bundle-v5'),
    ('testdata/core-bundle-v5', 'libmister-runtime', 'tests/fixtures/core-bundle-v5'),
    ('testdata/core-bundle-v5', 'misteross', 'tests/fixtures/core-bundle-v5'),
    ('testdata/core-persistence-v1', 'libmister-runtime', 'tests/fixtures/core-persistence-v1'),
    ('testdata/media-data-v1', 'libmister-runtime', 'tests/fixtures/media-data-v1'),
)
COPIED_FILES = (
    ('testdata/menu-display-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/menu-display-v1/exchanges.json'),
    ('testdata/menu-blitter-v1/exchanges.json', 'misteross', 'cores/fes-common/generated/menu-blitter-exchanges.json'),
    ('testdata/fes-application-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-application-v1/exchanges.json'),
    ('testdata/fes-application-v1/exchanges.json', 'misteross', 'cores/fes-common/generated/exchanges.json'),
    ('testdata/fes-application-v1/controllers.json', 'misteross', 'cores/fes-common/generated/controller-exchanges.json'),
    ('testdata/fes-media-stream-v1/exchanges.json', 'FogCast', 'protocol/testdata/fes-media-stream-v1/exchanges.json'),
    ('testdata/fes-media-stream-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-media-stream-v1/exchanges.json'),
    ('testdata/fes-media-stream-v1/exchanges.json', 'misteross', 'cores/fes-common/generated/stream-exchanges.json'),
    ('testdata/fes-media-stream-v1/exchanges.json', 'misteross', 'docs/contracts/testdata/fes-media-stream-v1/exchanges.json'),
    ('testdata/fes-gp-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-gp-v1/exchanges.json'),
    ('testdata/fes-gp-v1/exchanges.json', 'misteross', 'cores/fes-pong/generated/exchanges.json'),
    ('testdata/fes-simple-computer-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-simple-computer-v1/exchanges.json'),
    ('testdata/fes-computer-v1/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-computer-v1/exchanges.json'),
    ('testdata/fes-computer-v1/exchanges-1.1.json', 'libmister-runtime', 'tests/fixtures/fes-computer-v1/exchanges-1.1.json'),
    ('testdata/fes-computer-v1/exchanges.json', 'misteross', 'cores/fes-common/generated/computer-exchanges.json'),
    ('testdata/fes-computer-v1/exchanges-1.1.json', 'misteross', 'cores/fes-common/generated/computer-exchanges-1.1.json'),
    ('testdata/fes-core-v2/exchanges.json', 'libmister-runtime', 'tests/fixtures/fes-core-v2/exchanges.json'),
    ('testdata/fes-core-v2/exchanges.json', 'misteross', 'cores/fes-common/generated/core-v2-exchanges.json'),
    ('testdata/core-persistence-v1/exchanges.json', 'misteross', 'cores/fes-pong/generated/persistence-exchanges.json'),
    ('testdata/core-persistence-v1/records.json', 'FogCast', 'internal/misterruntime/testdata/core-persistence-v1/records.json'),
)
COMPONENT_FIXTURES = (
    # The kernel owns the UAPI; runtime keeps an exact self-contained consumer.
    ('FES', 'image/kernel/de25-dma/de25_dma.h',
     'libmister-runtime', 'src/native/linux/de25_dma.h'),
    ('FES', 'image/kernel/fes-de25-coherent/fes_de25_coherent_uapi.h',
     'libmister-runtime', 'src/native/linux/fes_de25_coherent_uapi.h'),
    ('FES', 'image/firmware/rtl_bt/rtl8761bu_fw.bin',
     'FES', 'platform/embedded/fesos/bt/hci/firmware/rtl8761bu_fw.bin'),
    ('FES', 'image/firmware/rtl_bt/rtl8761bu_config.bin',
     'FES', 'platform/embedded/fesos/bt/hci/firmware/rtl8761bu_config.bin'),
    ('FES', 'image/firmware/rtl_bt/LICENCE.rtlwifi_firmware.txt',
     'FES', 'platform/embedded/fesos/bt/hci/firmware/LICENCE.rtlwifi_firmware.txt'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-parts-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-parts-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-rom-package-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-rom-package-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-application-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-application-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-media-stream-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-media-stream-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-persistence-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-persistence-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-pc386-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-pc386-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-computer-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-computer-responses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-live-computer-statuses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-live-computer-statuses.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2.jsonl'),
    ('libmister-runtime', 'tests/fixtures/protocol-v2-edge-responses.jsonl',
     'FogCast', 'internal/misterruntime/testdata/protocol-v2-edge-responses.jsonl'),
)
CORE_SOURCES = ()
# Descriptive boards without a platform or generated runtime consumer yet.
VALIDATED = ('packages/board/de25_nano.yaml',)


def _pc_floppy_formats(sources: dict[str, Path]) -> int:
    """The fes.media.pc-floppy formats are written out in three places that must agree.

    The runtime's drive table (size, geometry, drives), its admitted sizes and
    FogCast's table (size, geometry, A:, B:, ADF, tracks). fes_computer.yaml carries only
    scalars, so the table is not generated.
    """
    runtime = sources['libmister-runtime']
    hardware = (runtime / 'src/native/hardware.cpp').read_text()
    table = re.search(r'kPc386FloppyFormats\[\] = \{(.*?)\};', hardware, re.S)
    drives = {'kDriveA': (True, False, False, False), 'kDriveB': (False, True, False, False), 'kDrivesAdf': (False, False, True, False),
              'kDrivesTracks': (False, False, False, True), '0': (False, False, False, False)}
    native = [(int(b), int(c), int(h), int(s), *drives[d]) for b, c, h, s, d in
              re.findall(r'\{(\d+), (\d+), (\d+), (\d+), (kDriveA|kDriveB|kDrivesAdf|kDrivesTracks|0)\}', table.group(1))] if table else []
    admitted = re.search(r'PcFloppySizeAdmitted.*?\{([^}]*)\}', (runtime / 'src/native/media_data.hpp').read_text(), re.S)
    sizes = [int(v) for v in re.findall(r'(\d+)u', admitted.group(1))] if admitted else []
    go = (sources['FogCast'] / 'protocol/pc_floppy.go').read_text()
    go_table = re.search(r'pcFloppyFormats = \[\]PcFloppyFormat\{(.*?)\n\}', go, re.S)
    fogcast = [(int(b), int(c), int(h), int(s), a == 'true', bb == 'true', adf == 'true', tracks == 'true')
               for b, c, h, s, a, bb, adf, tracks in
               re.findall(r'\{(\d+), (\d+), (\d+), (\d+), (true|false), (true|false), (true|false), (true|false)\}', go_table.group(1))] if go_table else []
    if not native or native != fogcast:
        raise ValueError('pc386 floppy formats differ between libmister-runtime hardware.cpp and FogCast protocol/pc_floppy.go')
    if sizes != [row[0] for row in native]:
        raise ValueError('pc386 floppy sizes in libmister-runtime media_data.hpp differ from its drive table')
    return len(native)


# Tables written out by hand in more than one component, each checked by a
# function of the source trees.
TABLE_CHECKS = (_pc_floppy_formats,)


def _run(packages, command, source):
    return subprocess.check_output(
        ['go', 'run', './cmd/mister-packages', command, source], cwd=packages,
        env=build_environment())


def check(root: Path, sources: dict[str, Path] | None = None):
    """Validate package YAML, generated bytes, and all copies of the core pins.

    A supplied mapping selects the source trees (including immutable build
    snapshots). No consumer or package file is written.
    """
    root = Path(root)
    if sources is None:
        sources = {name: root / 'sources' / name for name in
                   ('FogCast', 'libmister-runtime', 'misteross', 'mister-packages')}
    sources = {name: Path(path) for name, path in sources.items()}
    sources["FES"] = root
    packages = sources['mister-packages']
    for source in sorted({item[1] for item in GENERATED} | set(VALIDATED)):
        _run(packages, 'validate', source)
    with tempfile.TemporaryDirectory(prefix='fes-generated-') as temporary:
        for index, (command, source, component, destination) in enumerate(GENERATED):
            emitted = Path(temporary) / str(index)
            emitted.write_bytes(_run(packages, command, source))
            consumer = sources[component] / destination
            if emitted.read_bytes() != consumer.read_bytes():
                raise ValueError(f'generated {component}/{destination} differs from mister-packages; regenerate it in the consumer repository')
    for source, component, destination in COPIED_TREES:
        canonical = packages / source
        consumer = sources[component] / destination
        if not canonical.is_dir() or canonical.is_symlink():
            raise ValueError(f'fixture mister-packages/{source} must be a directory')
        if not consumer.is_dir() or consumer.is_symlink():
            raise ValueError(f'fixture {component}/{destination} must be a directory')
        canonical_files = {path.relative_to(canonical) for path in canonical.rglob('*') if path.is_file()}
        consumer_files = {path.relative_to(consumer) for path in consumer.rglob('*') if path.is_file()}
        if canonical_files != consumer_files:
            raise ValueError(f'fixture {component}/{destination} differs from mister-packages member set')
        for relative in canonical_files:
            if (canonical / relative).read_bytes() != (consumer / relative).read_bytes():
                raise ValueError(f'fixture {component}/{destination}/{relative} differs from mister-packages')
    for source, component, destination in COPIED_FILES:
        if (packages / source).read_bytes() != (sources[component] / destination).read_bytes():
            raise ValueError(f'fixture {component}/{destination} differs from mister-packages')
    for owner, source, component, destination in COMPONENT_FIXTURES:
        if (sources[owner] / source).read_bytes() != (sources[component] / destination).read_bytes():
            raise ValueError(f'fixture {component}/{destination} differs from {owner}')
    for table_check in TABLE_CHECKS:
        table_check(sources)
    return {'generated_files': len(GENERATED), 'source_pin_copies': 0,
            'fixture_copies': len(COPIED_TREES) + len(COPIED_FILES) + len(COMPONENT_FIXTURES)}


def main():
    try:
        from inputs import validate
        import de25_boot_script
        root = Path(__file__).resolve().parents[1]
        validate(root)
        de25_boot_script.sealed_splash(root)
        result = check(root)
        import sys
        subprocess.run([sys.executable, str(root / 'scripts/hil_go_inventory.py'), '--check'],
                       cwd=root, check=True)
        subprocess.run([sys.executable, str(root / 'sources/misteross/scripts/closure_tools/manifest.py'), 'check'],
                       cwd=root / 'sources/misteross', check=True, stdout=subprocess.DEVNULL)
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        raise SystemExit(f'consistency: {error}') from error
    print(f"consistency: package YAML valid; {result['generated_files']} generated consumers, {result['fixture_copies']} fixture copies and {result['source_pin_copies']} copied source pins match")


if __name__ == '__main__':
    main()
