"""Persona registry and source ownership for the DE25 HDMI PR shell."""

from boards.de25nano.pc386 import build as pc386_build
from boards.de25nano.producers import build_zx81_package as zx81_pkg
from boards.de25nano.zx81 import firmware as zx81_firmware
from scripts import pc386_quartus
from scripts.fes_build_common import BuildError

SHELL_DIR = 'boards/de25nano/hdmi_pr_shell'

PERSONA_ORDER = ('idle', 'zx81', '486sx', 'pong', 'riscv', 'spectrum', 'c64', 'pcxt', 'atari_st', 'apple2')
PERSONAS = {
    'idle': {
        'hardware_id': 0xc0030001,
        'core_id': 'fes.menu',
        'revision': 'persona_idle_b2',
        'entity': 'hdmi_pr_realcore_slot_idle',
    },
    'zx81': {
        'hardware_id': 0xc0030002,
        'core_id': 'fes.zx81',
        'revision': 'persona_zx81_b2',
        'entity': 'hdmi_pr_realcore_slot_zx81',
    },
    '486sx': {
        'hardware_id': 0xc0030003,
        'core_id': 'fes.pc386',
        'revision': 'persona_486sx_b2',
        'entity': 'hdmi_pr_realcore_slot_486sx',
    },
    'pong': {
        'hardware_id': 0xc0030004,
        'core_id': 'fes.pong',
        'revision': 'persona_pong_b2',
        'entity': 'hdmi_pr_realcore_slot_pong',
    },
    'riscv': {
        'hardware_id': 0xc0030005,
        'core_id': 'fes.riscv',
        'revision': 'persona_riscv_b2',
        'entity': 'hdmi_pr_realcore_slot_riscv',
    },
    'spectrum': {
        'hardware_id': 0xc0030006,
        'core_id': 'fes.spectrum',
        'revision': 'persona_spectrum_b2',
        'entity': 'hdmi_pr_realcore_slot_spectrum',
    },
    'c64': {
        'hardware_id': 0xc0030007,
        'core_id': 'fes.c64',
        'revision': 'persona_c64_b2',
        'entity': 'hdmi_pr_realcore_slot_c64',
    },
    'pcxt': {
        'hardware_id': 0xc0030008,
        'core_id': 'fes.pcxt-dos',
        'revision': 'persona_pcxt_b2',
        'entity': 'hdmi_pr_realcore_slot_pcxt',
    },
    'atari_st': {
        'hardware_id': 0xc0030009,
        'core_id': 'fes.atari-st',
        'revision': 'persona_atari_st_b2',
        'entity': 'hdmi_pr_realcore_slot_atari_st',
    },
    'apple2': {
        'hardware_id': 0xc003000a,
        'core_id': 'fes.apple2',
        'revision': 'persona_apple2_b2',
        'entity': 'hdmi_pr_realcore_slot_apple2',
    },
}

# Files under SHELL_DIR that only explore.stage_<persona>_sources copies in.
PERSONA_SHELL_FILES = {
    'zx81': ('persona_zx81_wrapper.v',),
    '486sx': ('persona_486sx_wrapper.v', 'persona_486sx_b2.sdc'),
    'pong': ('persona_pong_wrapper.v', 'persona_pong_b2.sdc'),
    'riscv': ('persona_riscv_wrapper.v', 'persona_riscv_b2.sdc'),
    'spectrum': ('spectrum_pr_tape_store.v', 'persona_spectrum_wrapper.v', 'persona_spectrum_b2.sdc'),
    'c64': ('c64_pr_disk_store.v', 'persona_c64_wrapper.v', 'persona_c64_b2.sdc'),
    'pcxt': ('pcxt_pr_video_dpram.v', 'pcxt_pr_window_memory.v', 'persona_pcxt_wrapper.v', 'persona_pcxt_b2.sdc'),
    'atari_st': ('atari_st_pr_window_memory.v', 'persona_atari_st_wrapper.v', 'persona_atari_st_b2.sdc'),
    'apple2': ('apple2_pr_firmware_rom.v', 'apple2_pr_disk_store.v', 'persona_apple2_wrapper.v', 'persona_apple2_b2.sdc'),
    # Synchronous-reset PR-slot mailbox/firmware variants staged by the
    # spectrum, c64, pcxt, atari_st, and apple2 persona revisions only.
    'spectrum+c64+pcxt+atari_st+apple2': ('fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v'),
}
PERSONA_ONLY_PATHS = frozenset(
    f'{SHELL_DIR}/{name}' for names in PERSONA_SHELL_FILES.values() for name in names
)

def _repo_rel(path: str) -> str:
    prefix = 'sources/misteross/'
    return path[len(prefix):] if path.startswith(prefix) else path


def persona_source_roots(pid: str) -> set[str]:
    """Return the source roots one persona adds to the shell; the idle slot adds none."""
    if pid not in PERSONAS:
        raise BuildError('unknown HDMI+PR persona: ' + str(pid))
    roots: set[str] = set()
    if pid == 'zx81':
        roots.update(zx81_pkg.SOURCE_ROOTS)
        roots.update(('boards/de25nano/zx81', 'boards/de25nano/zx81-hps', 'cores/fes-zx81/openrom'))
        roots.update(_repo_rel(path) for path in zx81_firmware.INPUTS)
        # explore.stage_zx81_sources copies these beside the zx81 producer roots.
        roots.update(('boards/de25nano/shared-rtl/fes_zx81_core.v', 'cores/fes-zx81/rtl/zx81_video_720p.v'))
    if pid == '486sx':
        roots.update((
            'boards/de25nano/pc386',
            'cores/fes-pc386/rtl',
            'cores/fes-pc386/vendor/opl2_fpga',
            'cores/fes-pc386/firmware',
            'cores/fes-pc386/toolchain.lock',
            'cores/fes-common/rtl/i386',
            'cores/fes-common/vendor/kf8253',
            'cores/fes-common/vendor/kf8259',
            'cores/fes-common/rtl/fes_dma8237.sv',
            'cores/fes-common/rtl/fes_hps_ddr_guard.v',
            'cores/fes-common/generated/fes_application.vh',
            'scripts/pc386_quartus.py',
            'scripts/yosys_netlist.py',
            'scripts/fit_i386_device.py',
            'scripts/build_pc386_firmware.py',
        ))
        roots.update(pc386_quartus.MACHINE_SOURCES)
        roots.update(_repo_rel(path) for path in pc386_build.SOURCES)
    if pid == 'pong':
        roots.update((
            'cores/pong/rtl/pong_game.sv',
            'cores/fes-pong/rtl/fes_gp.v',
            'cores/fes-pong/generated/fes_gp.vh',
            'cores/fes-common/rtl/fes_video_720p.v',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    if pid == 'riscv':
        roots.update((
            'cores/fes-riscv/rtl',
            'cores/fes-riscv/firmware',
            'cores/fes-common/rtl/riscv',
            'cores/fes-common/rtl/fes_video_720p.v',
            'cores/fes-common/rtl/fes_application_gp.v',
            'cores/fes-common/generated/fes_application.vh',
            'boards/de25nano/shared-rtl/fes_gp_crossing.v',
        ))
    if pid == 'spectrum':
        roots.update((
            'boards/de25nano/spectrum/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_spectrum_firmware_rom.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/rtl/z80',
            'cores/fes-spectrum/rtl',
            'cores/fes-zx81/expansions/zonx_ay.v',
        ))
    if pid == 'c64':
        roots.update((
            'boards/de25nano/c64/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_c64_firmware_rom.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/rtl/cpu6502',
            'cores/fes-c64/rtl',
        ))
    if pid == 'pcxt':
        roots.update((
            'boards/de25nano/pcxt/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_pcxt_firmware.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-pcxt/rtl',
            'cores/fes-pcxt/expansions',
            'cores/fes-pcxt/vendor/kf8255',
            'cores/fes-pcxt/vendor/mcl86',
            'cores/fes-common/vendor/kf8253',
            'cores/fes-common/vendor/kf8259',
            'cores/fes-common/rtl/fes_dma8237.sv',
            'cores/fes-common/rtl/fes_video_part_direct.v',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/generated/fes_pcxt_isa.vh',
            'cores/fes-common/generated/fes_video_part.vh',
        ))
    if pid == 'atari_st':
        roots.update((
            'boards/de25nano/atari-st/derive.py',
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/fes_st_rom_sdram.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/generated/fes_video_part.vh',
            'cores/fes-common/rtl/fes_video_part_direct.v',
            'cores/fes-common/rtl/fx68k',
            'cores/fes-atari-st/rtl',
            'cores/fes-zx81/expansions/zonx_ay.v',
        ))
    if pid == 'apple2':
        roots.update((
            'boards/de25nano/shared-rtl/fes_computer_mailbox.v',
            'boards/de25nano/shared-rtl/fes_firmware_upload.v',
            'boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh',
            'cores/fes-common/generated/fes_computer.vh',
            'cores/fes-common/rtl/cpu6502',
            'cores/fes-apple2/rtl',
        ))
    if pid != 'idle' and not roots:
        # Without roots its cache key would bind only the persona tooling.
        raise BuildError('HDMI+PR persona has no declared source roots: ' + pid)
    return roots
