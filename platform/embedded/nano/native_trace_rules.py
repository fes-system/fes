"""Shared patterns, constants, and continuation helpers for Nano trace decoding."""

import hashlib
import importlib
import importlib.util
from pathlib import Path
import re
import sys

_HERE = Path(__file__).resolve().parent


def load_sibling(module_name):
    """Load a sibling Nano trace module whether or not this directory is on sys.path."""
    existing = sys.modules.get(module_name)
    if existing is not None:
        return existing
    if __package__:
        return importlib.import_module(f'{__package__}.{module_name}')
    if str(_HERE) in sys.path:
        return importlib.import_module(module_name)
    cache_name = f'_native_trace_sibling_{module_name}'
    cached = sys.modules.get(cache_name)
    if cached is not None:
        return cached
    spec = importlib.util.spec_from_file_location(cache_name, _HERE / f'{module_name}.py')
    module = importlib.util.module_from_spec(spec)
    sys.modules[cache_name] = module
    added_path = str(_HERE) not in sys.path
    if added_path:
        sys.path.insert(0, str(_HERE))
    try:
        spec.loader.exec_module(module)
    finally:
        if added_path and str(_HERE) in sys.path:
            sys.path.remove(str(_HERE))
    return module


capability_trace = load_sibling('capability_trace')
fat_file_trace = load_sibling('fat_file_trace')

MAX_BYTES = 1 << 20
MASTER_RESET = 0xff21bfbf  # nano_boot.h: functional and OCP resets
SD_RESET = 0x80  # controller only; unused SD ECC diagnostics must stay held
SD_BUSY = 0xb07
BRIDGES = 0xf
OWNED_FLAGS = (0x46424f31 << 32) | 0xdf
AFFINITY_MASK = 0xff00ffffff
VENDOR_PHASES = ('enter',) + tuple(
    name + '-' + edge
    for name in ('reset', 'cpu-data', 'rw-cache', 'nobits-cache', 'bss', 'stack', 'setup')
    for edge in ('before', 'after')
)

STAGES = (
    'spl', 'initial', 'scope', 'mmc', 'fit', 'spl_handoff',
    'el3_capture_before', 'el3_capture_after', 'provider',
    'uboot', 'dram', 'prompt', 'boot', 'memory', 'before-entry',
    'after-remove', 'live', 'handoff', 'el2', 'el1', 'go',
)
LOADER_STAGES = STAGES[:STAGES.index('prompt') + 1]
ACTIVITY_PHASES = ('initial', 'initial-held', 'run', 'return', 'return-held', 'relaunch', 'final', 'final-held')
H = r'[0-9a-f]{1,16}'
W = r'[0-9a-f]{8}'
SCRATCH_PATTERN_SHA256 = hashlib.sha256(bytes((i * 37 + (i // 512) * 17 + 0x5a) & 255 for i in range(4096))).hexdigest()
SCRATCH_WRITE_PHASES = ('verified', 'written', 'contained', 'resumed', 'pass')
SCRATCH_WRITE_RULES = tuple(
    (
        'scratch_' + stage,
        rf'FES_NANO_SDWRITE {stage.upper()} cid=(?P<cid>[0-9a-f]{{30}}) sectors=(?P<sectors>[0-9]{{1,20}}) '
        rf'lba=(?P<lba>[0-9]{{1,20}}) count=(?P<count>[0-9]{{1,3}}) owner=(?P<owner>{H}) '
        rf'generation=(?P<sd_generation>[0-9]{{1,20}}) sha256=(?P<sha256>[0-9a-f]{{64}})',
    )
    for stage in SCRATCH_WRITE_PHASES
)
RULES = [(name, re.compile(pattern)) for name, pattern in (
    ('spl', r'U-Boot SPL[^\r\n]*?-fes-nano-(?P<id>[0-9a-f]{16})(?:[ \t].*)?'),
    ('initial', rf'FES_NANO_SPL BEGIN cause=(?P<cause>{W}) per0=(?P<per0>{W}) bridge=(?P<bridge>{W}) cpus=(?P<cpus>{W}) release=(?P<release>{W}) kind=(?P<kind>[0-7]) valid=(?P<valid>[01])'),
    ('scope', rf'FES_NANO_SPL SCOPE mpidr=(?P<mpidr>{H}) core=(?P<core>[0-3]) cause_now=(?P<cause>{W}) cpus_now=(?P<cpus>{W}) release_now=(?P<release>{W}) reset_timeouts=(?P<timeouts>{W})'),
    ('mmc', r'Trying to boot from MMC1'),
    ('fit', r'FES_NANO_SPL FIT verified before parsing'),
    ('spl_handoff', rf'FES_NANO_SPL HANDOFF owner=(?P<owner>{H}) epoch=(?P<epoch>{H}) per0=(?P<per0>{W}) bridge=(?P<bridge>{W}) sd=(?P<sd>{W})'),
    ('spl_barrier', r'FES_NANO_SPL BARRIER phase=(?P<phase>before|after)'),
    ('spl_atf_step', r'FES_NANO_SPL ATF_STEP phase=(?P<phase>entry|hash-before|hash-after)'),
    ('spl_atf', rf'FES_NANO_SPL ATF target=(?P<target>{H}) bl32=(?P<bl32>{H}) bl33=(?P<bl33>{H}) fdt=(?P<fdt>{H}) params=(?P<params>{H}) cold=(?P<cold>{H}) cookie=(?P<cookie>{H}) el=(?P<el>[0-3]) mpidr=(?P<mpidr>{H}) sctlr=(?P<sctlr>{H}) scr=(?P<scr>{H}) daif=(?P<daif>{H}) bytes=(?P<bytes>[0-9]{{1,10}}) sha256=(?P<sha256>[0-9a-f]{{64}})'),
    ('el3_capture', rf'(?:NOTICE:[ \t]+)?FES_NANO_EL3_CAPTURE phase=(?P<phase>before|after) pointer=(?P<pointer>{H}) cookie=(?P<cookie>{H})'),
    ('capability', capability_trace.PATTERN),
    ('smmu', r'(?:NOTICE:[ \t]+)?FES_NANO_SMMU status=(?P<status>-?[0-9]{1,10}) reads=(?P<reads>[0-9]{1,3}) ' +
        ' '.join(key + r'=(?P<' + key + r'>[0-9a-f]{1,8})' for key in
                 ('idr0', 'idr1', 'aidr', 's_idr1', 'cr0', 'ack', 'gbpa', 'agbpa', 's_cr0', 's_ack', 's_init', 's_gbpa', 's_agbpa')) +
        r' identified=(?P<identified>[01]) settled=(?P<settled>[01]) bypass_controls_clear=(?P<bypass_controls_clear>[01]) access=unqualified'),
    ('provider', rf'(?:NOTICE:[ \t]+)?FES_NANO_OWNED_BOOT provider=(?P<provider>-?[0-9]{{1,10}}) result=(?P<result>-?[0-9]{{1,10}}) reset=(?P<bridge>{W})'),
    ('usb_setup', r'(?:NOTICE:[ \t]+)?FES_NANO_USB_SETUP status=(?P<status>-?[0-9]{1,10}) board_error=(?P<board_error>-?[0-9]{1,10}) platform_error=(?P<platform_error>-?[0-9]{1,10}) data=held'),
    ('sd_platform', r'(?:NOTICE:[ \t]+)?FES_NANO_SD_PLATFORM setup=(?P<setup>-?[0-9]{1,10}) ready=(?P<ready>[01])'),
    ('uboot', r'U-Boot (?!SPL)[^\r\n]*?-fes-nano-(?P<id>[0-9a-f]{16})(?:[ \t].*)?'),
    ('dram', r'DRAM:[ \t]+1 GiB'),
    ('prompt', r'SOCFPGA_AGILEX5 # (?:fesboot)?'),
    ('autoboot', r'Hit any key to stop autoboot:  2 \x08\x08\x08 1 \x08\x08\x08 0 '),
    ('boot', r'FES_NANO_BOOT id=(?P<id>[0-9a-f]{16})'),
    ('memory', rf'FES_NANO_MEMORY ram_top=(?P<ram_top>{H}) sp=(?P<sp>{H}) malloc=(?P<malloc_start>{H})\.\.(?P<malloc_end>{H}) reloc=(?P<reloc>{H}) fdt=(?P<fdt>{H})'),
    ('owned', rf'FES_NANO_OWNED phase=(?P<phase>[a-z-]{{1,32}}) status=(?P<status>-?[0-9]{{1,10}}) flags=(?P<flags>{H}) owner=(?P<owner>{H}) generation=(?P<generation>{H})'),
    ('live', rf'FES_NANO_HANDOFF affinity=(?P<affinity>{H}) counter=(?P<counter>[0-9]{{1,20}}) cpus=(?P<cpu0>-?[0-9]{{1,10}}),(?P<cpu1>-?[0-9]{{1,10}}),(?P<cpu2>-?[0-9]{{1,10}}),(?P<cpu3>-?[0-9]{{1,10}}) per0=(?P<per0>{W}) bridges=(?P<bridge>{W})'),
    ('handoff', r'FES_NANO_HANDOFF PASS serial-only'),
    ('el2', r'FES_ENTRY EL2 CLEAN'),
    ('el1', r'FES_ENTRY EL1 HANDOFF'),
    ('go', r'FES_NATIVE_GO_PROBE PASS os=tamago board=de25-nano'),
    ('hps_context', rf'FES_NATIVE_HPS_CONTEXT PASS sha256=(?P<sha256>[0-9a-f]{{64}}) package_id=(?P<package_id>[0-9a-f]{{64}}) build_id=(?P<build_id>[0-9a-f]{{32}}) owner=(?P<owner>{H}) generation=(?P<generation>{H}) (?:runtime_)?programming=unavailable'),
    ('cpu_mapping', r'FES_NATIVE_CPU_MAPPING PASS el=(?P<el>[0-3]) ' +
        ' '.join(key + r'=(?P<' + key + r'>[0-9a-f]{1,16})' for key in ('sctlr', 'tcr', 'root', 'mair', 'mmfr0', 'mpidr')) + ' ' +
        ' '.join(key + r'=(?P<' + key + r'>' + ('[0-9a-f]{1,16}' if key.endswith('_base') else '[0-9]{1,10}') + ')'
                 for key in ('ram_base', 'ram_bytes', 'control_base', 'control_bytes', 'dma_base', 'dma_bytes', 'reader_base', 'reader_bytes', 'firmware_base', 'firmware_bytes')) +
        r' reads=(?P<reads>[0-9]{1,5}) translations=(?P<translations>[0-9]{1,5}) bytes=(?P<bytes>[0-9]{1,10}) descriptor_sha256=(?P<descriptor_sha256>[0-9a-f]{64}) ' +
        rf'owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) data_held=1 runtime_admission=unavailable'),
    ('hps_io_begin', rf'(?:NOTICE:[ \t]+)?FES_NANO_HPS_IO_BEGIN part=(?P<part>[01]) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) count=(?P<count>[0-9]{{1,3}}) busy=(?P<busy>[01])'),
    ('hps_io_row', r'(?:NOTICE:[ \t]+)?FES_NANO_HPS_IO_ROW pass=(?P<pass>[01]) index=(?P<index>[0-9]{1,3}) ' +
        ' '.join(key + r'=(?P<' + key + r'>[0-9a-f]{1,8})' for key in ('offset', 'expected', 'observed'))),
    ('hps_io_end', rf'(?:NOTICE:[ \t]+)?FES_NANO_HPS_IO_END part=(?P<part>[01]) status=(?P<status>[0-9]{{1,10}}) reads=(?P<reads>[0-9]{{1,3}}) error=(?P<error>-?[0-9]{{1,10}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) data=held'),
    ('hps_io_pass', rf'FES_NATIVE_HPS_IO PASS map_sha256=(?P<map_sha256>[0-9a-f]{{64}}) count=(?P<count>[0-9]{{1,3}}) reads=(?P<reads>[0-9]{{1,3}}) owner=(?P<owner>{H}) generation=(?P<generation>{H}) data_held=1 runtime_admission=unavailable'),
    ('configuration_package', rf'FES_NANO_LOAD_PACKAGE CONTAINED package_id=(?P<package_id>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}}) source=sd storage_active=0'),
    ('identity_transition', rf'(?:NOTICE:[ \t]+)?FES_NANO_IDENTITY phase=(?P<phase>[a-z-]{{1,24}}) owner=(?P<owner>{H}) generation=(?P<generation>{H}) reset=(?P<reset>{H}) base=(?P<base>{H})'),
    ('fpga_query', r'(?:NOTICE:[ \t]+)?FES_NANO_CONFIG_QUERY command=4 words=6'),
    ('fpga_status', rf'(?:NOTICE:[ \t]+)?FES_NANO_CONFIG_STATUS status=(?P<status>-?[0-9]{{1,10}}) words=(?P<words>[0-9]{{1,3}}) state=(?P<state>{H}) version=(?P<version>{H}) pins=(?P<pins>{H}) soft=(?P<soft>{H}) error_location=(?P<error_location>{H}) error_details=(?P<error_details>{H}) ready=(?P<ready>[01])'),
    ('identity_access', rf'(?:NOTICE:[ \t]+)?FES_NANO_IDENTITY_ACCESS phase=(?P<phase>before|after) ordinal=(?P<ordinal>[0-9]{{1,2}}) offset=(?P<offset>{H}) value=(?P<value>{H})'),
    ('fpga_unready', rf'FES_NATIVE_FPGA_UNREADY CLOSED owner=(?P<owner>{H}) generation=(?P<generation>{H}) programming=unavailable'),
    ('fpga_status_closed', rf'FES_NATIVE_FPGA_STATUS CLOSED ready=(?P<ready>[01]) owner=(?P<owner>{H}) generation=(?P<generation>{H}) programming=unavailable'),
    ('fpga_identity', rf'FES_NATIVE_FPGA_IDENTITY PASS package_id=(?P<package_id>[0-9a-f]{{64}}) build_id=(?P<build_id>[0-9a-f]{{32}}) abi=(?P<abi>{H}) base=(?P<base>{H}) map_sha256=(?P<map_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<generation>{H}) data_held=1 (?:runtime_)?programming=unavailable'),
    ('computer_control', rf'FES_NATIVE_COMPUTER_CONTROL PASS package_id=(?P<package_id>[0-9a-f]{{64}}) build_id=(?P<build_id>[0-9a-f]{{32}}) base=(?P<base>{H}) map_sha256=(?P<map_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) held_ack=1 data_held=1 execution_observed=(?P<execution_observed>[01]) runtime_admission=unavailable'),
    ('computer_activity', rf'FES_NATIVE_COMPUTER_ACTIVITY phase=(?P<phase>[a-z-]{{1,20}}) fetches=(?P<fetches>[0-9]{{1,10}}) address=(?P<address>{H})'),
    ('menu_memory', rf'FES_NATIVE_FPGA_MENU_MEMORY PINNED cpu_base=(?P<cpu_base>{H}) bytes=(?P<bytes>[0-9]{{1,10}}) slots=(?P<slots>[0-9]{{1,10}}) slot_bytes=(?P<slot_bytes>[0-9]{{1,10}}) map_sha256=(?P<map_sha256>[0-9a-f]{{64}}) initial_sha256=(?P<initial_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) fpga_access=held lifetime=until-reboot'),
    ('reader_memory', rf'FES_NATIVE_FPGA_READER_MEMORY PINNED cpu_base=(?P<cpu_base>{H}) bus_base=(?P<bus_base>{H}) bytes=(?P<bytes>[0-9]{{1,10}}) arena_bytes=(?P<arena_bytes>[0-9]{{1,10}}) map_sha256=(?P<map_sha256>[0-9a-f]{{64}}) pattern_sha256=(?P<pattern_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) fpga_access=unqualified'),
    ('master_stop', rf'(?:NOTICE:[ \t]+)?FES_NANO_MASTER_STOP status=(?P<status>-?[0-9]{{1,10}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) reset=(?P<reset>{H}) reader_reads=(?P<reader_reads>[0-9]{{1,10}}) reader_polls=(?P<reader_polls>[0-9]{{1,10}}) disable=(?P<disable>[01]) probe_polls=(?P<probe_polls>[0-9]{{1,10}}) cancel=(?P<cancel>[01]) complete=(?P<complete>[01]) data=held'),
    ('ddr_firewall', rf'(?:NOTICE:[ \t]+)?FES_NANO_DDR_FIREWALL status=(?P<status>-?[0-9]{{1,10}}) owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) reset=(?P<reset>{H}) mpfe_reset=(?P<mpfe_reset>[01]) reads=(?P<reads>[0-9]{{1,10}}) enable=(?P<enable>[0-9a-f]{{1,8}}) base=(?P<base>{H}) bytes=(?P<bytes>[0-9]{{1,10}}) access=unqualified'),
    ('ddr_region', r'(?:NOTICE:[ \t]+)?FES_NANO_DDR_REGION index=(?P<index>[0-7]) ' +
        ' '.join(key + r'=(?P<' + key + r'>[0-9a-f]{1,8})' for key in ('base', 'baseext', 'limit', 'limitext'))),
    ('ddr_firewall_end', r'(?:NOTICE:[ \t]+)?FES_NANO_DDR_FIREWALL_END layout_known=(?P<layout_known>[01]) window_covered=(?P<window_covered>[01]) access=unqualified'),
    ('ddr_blocked', rf'FES_NATIVE_FPGA_DDR_READER BLOCKED owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) data_held=1 translation=unqualified drain=unqualified runtime_programming=unavailable'),
    ('storage', r'FES_STORAGE_PROBE board=de25-nano EL=1 counter=400000000Hz writes=disabled'),
    # SDHCI R2 supplies CID[127:8], exactly 15 bytes without CRC/end bits.
    ('read', rf'FES_NANO_SD READ bytes=(?P<bytes>[0-9]{{1,10}}) sha256=(?P<sha256>[0-9a-f]{{64}}) cid=(?P<cid>[0-9a-f]{{30}}) sectors=(?P<sectors>[0-9]{{1,20}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('scratch_plan', r'FES_NANO_SD SCRATCH_PLAN (?P<plan>\{[^\r\n]{1,2048}\})'),
    *SCRATCH_WRITE_RULES,
    *fat_file_trace.RULES,
    ('sd_transfer_clock', rf'FES_NANO_SDCLOCK SELECTED hz=(?P<hz>[0-9]{{1,10}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('contained', rf'FES_NANO_SD CONTAINED owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('resumed', rf'FES_NANO_SD RESUMED bytes=(?P<bytes>[0-9]{{1,10}}) sha256=(?P<sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('sd_pass', rf'FES_NANO_SD PASS read-only owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('package_probe', r'FES_SD_PACKAGE_PROBE board=de25-nano EL=1 counter=400000000Hz writes=disabled activation=unavailable'),
    ('package_retained', rf'FES_NANO_PACKAGE RETAINED package_id=(?P<package_id>[0-9a-f]{{64}}) payload_sha256=(?P<payload_sha256>[0-9a-f]{{64}}) payload_bytes=(?P<payload_bytes>[0-9]{{1,10}}) build_id=(?P<build_id>[0-9a-f]{{32}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('package_contained', rf'FES_NANO_PACKAGE CONTAINED package_id=(?P<package_id>[0-9a-f]{{64}}) payload_sha256=(?P<payload_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('package_resumed', rf'FES_NANO_PACKAGE RESUMED package_id=(?P<package_id>[0-9a-f]{{64}}) payload_sha256=(?P<payload_sha256>[0-9a-f]{{64}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
    ('package_pass', rf'FES_NANO_PACKAGE PASS read-only package_id=(?P<package_id>[0-9a-f]{{64}}) payload_sha256=(?P<payload_sha256>[0-9a-f]{{64}}) payload_bytes=(?P<payload_bytes>[0-9]{{1,10}}) owner=(?P<owner>{H}) generation=(?P<sd_generation>[0-9]{{1,20}})'),
)]
DECIMAL = {
    'kind', 'valid', 'core', 'provider', 'result', 'status', 'counter', 'hz',
    'cpu0', 'cpu1', 'cpu2', 'cpu3', 'setup', 'ready', 'bytes', 'sectors', 'sd_generation', 'payload_bytes', 'words', 'ordinal',
    'reads', 'identified', 'settled', 'bypass_controls_clear', 'arena_bytes', 'reader_reads', 'reader_polls', 'disable', 'probe_polls', 'cancel', 'complete',
    'index', 'layout_known', 'window_covered', 'mpfe_reset', 'fetches', 'execution_observed', 'part', 'pass', 'count', 'busy', 'error',
    'ram_bytes', 'control_bytes', 'dma_bytes', 'reader_bytes', 'firmware_bytes', 'translations', 'frame_bytes', 'row_bytes', 'stride', 'rows', 'board_error', 'platform_error', 'slots', 'slot_bytes', 'lba',
}
TEXT = {'id', 'phase', 'sha256', 'cid', 'package_id', 'payload_sha256', 'build_id', 'map_sha256', 'pattern_sha256', 'descriptor_sha256', 'frame_sha256', 'initial_sha256', 'plan', 'path'}


class _ComputerContinuation:
    # Created only after the first fully decoded boot/configuration/return.
    # A continuation proves a phase; it never grants loader readiness.
    def __init__(self, owner, generation, previous, storage_return=False):
        self.owner, self.generation, self.previous = owner, generation, previous
        self.storage_return = storage_return


def checked_scratch_plan(p):
    """Validate trusted expected plan data; this supplies no device permission."""
    if (not isinstance(p, dict) or set(p) != {'format', 'scope', 'cid', 'sectors', 'mbr_sha256', 'original_sha256'} or
            type(p['format']) is not int or p['format'] != 1 or p['scope'] != 'nano-sd-scratch-write-v1' or
            not isinstance(p['cid'], str) or not re.fullmatch('[0-9a-f]{30}', p['cid']) or p['cid'] in ('0' * 30, 'f' * 30) or
            type(p['sectors']) is not int or not 4096 <= p['sectors'] <= 1 << 32 or p['sectors'] % 1024 or
            any(not isinstance(p[k], str) or not re.fullmatch('[0-9a-f]{64}', p[k]) for k in ('mbr_sha256', 'original_sha256')) or
            p['original_sha256'] == SCRATCH_PATTERN_SHA256):
        raise ValueError('independently checked bounded scratch plan required')
    return dict(p)
