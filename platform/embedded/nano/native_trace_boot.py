"""Boot-stage decoder and validators for Nano serial trace probes."""

import hashlib
import importlib
import importlib.util
import json
from pathlib import Path
import re
import sys

_HERE = Path(__file__).resolve().parent


def _import_rules():
    existing = sys.modules.get('native_trace_rules')
    if existing is not None:
        return existing
    if __package__:
        return importlib.import_module(f'{__package__}.native_trace_rules')
    if str(_HERE) in sys.path:
        return importlib.import_module('native_trace_rules')
    cache_name = '_native_trace_sibling_native_trace_rules'
    cached = sys.modules.get(cache_name)
    if cached is not None:
        return cached
    spec = importlib.util.spec_from_file_location(cache_name, _HERE / 'native_trace_rules.py')
    module = importlib.util.module_from_spec(spec)
    sys.modules[cache_name] = module
    spec.loader.exec_module(module)
    return module


_rules = _import_rules()
_load_sibling = _rules.load_sibling

capability_trace = _load_sibling('capability_trace')
fault_status = _load_sibling('fault_status')
runtime_startup = _load_sibling('runtime_startup')
loader_progress = _load_sibling('loader_progress')
call_trace = _load_sibling('call_trace')
mmu_trace = _load_sibling('mmu_trace')
fat_file_trace = _load_sibling('fat_file_trace')
startup_policy = _load_sibling('startup')
reader_pattern = _load_sibling('hps_context').reader_pattern
context_digest = _load_sibling('hps_context').digest
validate_hps_io = _load_sibling('hps_io').validate

MAX_BYTES = _rules.MAX_BYTES
MASTER_RESET = _rules.MASTER_RESET
SD_RESET = _rules.SD_RESET
SD_BUSY = _rules.SD_BUSY
BRIDGES = _rules.BRIDGES
OWNED_FLAGS = _rules.OWNED_FLAGS
AFFINITY_MASK = _rules.AFFINITY_MASK
VENDOR_PHASES = _rules.VENDOR_PHASES
STAGES = _rules.STAGES
ACTIVITY_PHASES = _rules.ACTIVITY_PHASES
SCRATCH_PATTERN_SHA256 = _rules.SCRATCH_PATTERN_SHA256
SCRATCH_WRITE_PHASES = _rules.SCRATCH_WRITE_PHASES
RULES = _rules.RULES
DECIMAL = _rules.DECIMAL
TEXT = _rules.TEXT
_ComputerContinuation = _rules._ComputerContinuation
checked_scratch_plan = _rules.checked_scratch_plan


def _validate_boot_options(data, build_id, owner_seed, storage, scratch_inspect, scratch_write, fat_file,
                           sd_transfer_clock, package, hps_context, hps_io, fpga_identity,
                           fpga_configuration, fpga_unready, fpga_status_only, configuration_storage,
                           smmu_observe, reader_memory, computer, computer_activity, cpu_mapping,
                           capture_trace, atf, usb_control, usb_shared, firmware_ram_trace, firmware_mmu,
                           boot_startup, capability_observe, _continuation, _menu_prefix):
    if (not isinstance(build_id, str) or not re.fullmatch('[0-9a-f]{16}', build_id) or
            type(owner_seed) is not int or not 0 < owner_seed < 1 << 64 or not owner_seed & 1):
        raise ValueError('checked build ID and nonzero odd uint64 owner seed required')
    if not isinstance(data, (str, bytes, bytearray, memoryview)):
        raise TypeError('serial bytes or text required')
    selected_startup = startup_policy.checked(boot_startup) if boot_startup is not None else startup_policy.policy(False)
    startup_stage = 'autoboot' if selected_startup['mode'] == 'autoboot' else 'prompt'
    mmu_expected = mmu_trace.parameters(firmware_mmu)
    if mmu_expected is not None and (not firmware_ram_trace or _continuation is not None):
        raise ValueError('MMU trace requires the complete first cold RAM boot')
    if type(firmware_ram_trace) is not bool or firmware_ram_trace and (atf is None or not capture_trace or _continuation is not None):
        raise ValueError('firmware RAM trace requires an explicit cold ATF descriptor')
    if type(capability_observe) is not bool or capability_observe and (
            atf is None or not capture_trace or not firmware_ram_trace or mmu_expected is None or smmu_observe):
        raise ValueError('capability observation requires its explicit cold mapped boot selection')
    if type(capture_trace) is not bool:
        raise ValueError('secure capture trace selection must come from the checked build')
    if type(scratch_inspect) is not bool or scratch_inspect and storage is None:
        raise ValueError('scratch inspection requires the explicitly selected storage diagnostic')
    if fat_file is not None:
        fat_file = fat_file_trace.checked_plan(fat_file)
    if type(sd_transfer_clock) is not int or sd_transfer_clock not in (0, 25000000) or sd_transfer_clock and fat_file is None:
        raise ValueError('25 MHz SD observation requires its explicitly selected FAT file diagnostic')
    if scratch_write is not None or fat_file is not None:
        if scratch_write is not None:
            scratch_write = checked_scratch_plan(scratch_write)
        if (any(v is not None for v in (storage, package, hps_context, hps_io, fpga_identity, reader_memory, computer, cpu_mapping, _continuation, firmware_mmu)) or
                scratch_write is not None and fat_file is not None or
                any((scratch_inspect, usb_control, usb_shared, smmu_observe, fpga_configuration, fpga_unready, fpga_status_only, configuration_storage, computer_activity, firmware_ram_trace, _menu_prefix))):
            raise ValueError('SD write requires its separate cold SD-only diagnostic')
    if type(computer_activity) is not bool or computer_activity and computer is None:
        raise ValueError('computer activity requires its explicitly selected source-bound computer probe')
    if type(usb_shared) is not bool or usb_shared and (not usb_control or package is None):
        raise ValueError('shared USB boot requires explicitly selected USB and SD/package prefix')
    if type(_menu_prefix) is not bool:
        raise ValueError('explicit separate menu prefix required')
    reader_prefix = _menu_prefix
    if type(usb_control) is not bool or usb_control and (not capture_trace or hps_context is None or hps_io is None or
            storage is not None or package is not None and not usb_shared or fpga_identity is not None or
            fpga_configuration or configuration_storage or smmu_observe or reader_memory is not None or
            computer is not None or computer_activity or cpu_mapping is not None or _continuation is not None or reader_prefix):
        raise ValueError('USB control requires its separate cold source-context and HPS I/O diagnostic')
    if (reader_prefix and
            (not configuration_storage or reader_memory is None or fpga_identity is None or computer is not None or
             fpga_unready or fpga_status_only or _continuation is not None)):
        raise ValueError('menu prefix requires its explicit stored memory/identity scope')
    continued = _continuation is not None
    if continued and (type(_continuation) is not _ComputerContinuation or
            any(type(v) is not int for v in (_continuation.owner, _continuation.generation, _continuation.previous)) or
            not 0 < _continuation.owner < 1 << 64 or not 0 < _continuation.previous < _continuation.generation <= (1 << 64) - 3 or
            type(_continuation.storage_return) is not bool or
            _continuation.generation != _continuation.previous + (5 if _continuation.storage_return else 2) or computer is None or reader_memory is None or
            not configuration_storage or not computer_activity or smmu_observe):
        raise ValueError('checked preceding computer return required for a reload continuation')
    # Current cold builds always emit the pair. Archived captures made before
    # that instrumentation require an explicit historical format selection;
    # never infer a weaker format from missing serial records.
    base_stages = STAGES if capture_trace else tuple(s for s in STAGES if not s.startswith('el3_capture_'))
    if startup_stage == 'autoboot':
        base_stages = tuple(startup_stage if name == 'prompt' else name for name in base_stages)
    if atf is not None:
        checked_atf_descriptor = _load_sibling('prepare_uboot').checked_atf_descriptor
        if not capture_trace:
            raise ValueError('checked loaded BL31 handoff descriptor required')
        atf = checked_atf_descriptor(atf)
        index = base_stages.index('spl_handoff') + 1
        base_stages = base_stages[:index] + (
            'spl_barrier_before', 'spl_barrier_after', 'spl_atf_entry',
            'spl_atf_hash_before', 'spl_atf_hash_after', 'spl_atf',
        ) + base_stages[index:]
    if storage is not None and (not isinstance(storage, dict) or set(storage) != {'bytes', 'sha256'} or
            type(storage['bytes']) is not int or not 0 < storage['bytes'] <= 1 << 20 or
            not isinstance(storage['sha256'], str) or not re.fullmatch('[0-9a-f]{64}', storage['sha256'])):
        raise ValueError('independently checked recovery manifest size/hash required')
    if package is not None and (not isinstance(package, dict) or
            set(package) != {'package_id', 'payload_sha256', 'payload_bytes', 'build_id'} or
            type(package['payload_bytes']) is not int or not 0 < package['payload_bytes'] <= 8 << 20 or
            any(not isinstance(package[key], str) or not re.fullmatch('[0-9a-f]{' + str(size) + '}', package[key])
                for key, size in (('package_id', 64), ('payload_sha256', 64), ('build_id', 32)))):
        raise ValueError('independently checked package/payload/build identities required')
    if storage is not None and package is not None:
        raise ValueError('select exactly one native SD diagnostic')
    if (type(fpga_configuration) is not bool or type(fpga_unready) is not bool or type(fpga_status_only) is not bool or
            fpga_configuration and fpga_identity is None or fpga_unready and not fpga_configuration or
            fpga_status_only and (not fpga_configuration or fpga_unready)):
        raise ValueError('configuration/readiness observation requires the explicit FPGA identity diagnostic')
    if fpga_identity is not None:
        if (not isinstance(fpga_identity, dict) or set(fpga_identity) != {'sha256', 'package_id', 'build_id', 'control_abi', 'cpu_base', 'map_sha256'} or
                type(fpga_identity['control_abi']) is not int or fpga_identity['control_abi'] != (0x10203043 if _menu_prefix else 0x10203041 if reader_memory is not None else 0x10203040) or
                type(fpga_identity['cpu_base']) is not int or fpga_identity['cpu_base'] != 0x20010400 or
                not isinstance(fpga_identity['map_sha256'], str) or not re.fullmatch('[0-9a-f]{64}', fpga_identity['map_sha256']) or
                int(fpga_identity['map_sha256'], 16) == 0):
            raise ValueError('independently checked source, endpoint and control-map identities required')
        if hps_context is not None or storage is not None or package is not None:
            raise ValueError('select exactly one native diagnostic')
        hps_context = {key: fpga_identity[key] for key in ('sha256', 'package_id', 'build_id')}
    if hps_context is not None:
        if (not isinstance(hps_context, dict) or set(hps_context) != {'sha256', 'package_id', 'build_id'} or
                any(not isinstance(hps_context[key], str) or not re.fullmatch('[0-9a-f]{' + str(size) + '}', hps_context[key]) or
                    int(hps_context[key], 16) == 0 for key, size in (('sha256', 64), ('package_id', 64), ('build_id', 32)))):
            raise ValueError('independently checked HPS source-context identities required')
        if storage is not None or package is not None and not usb_shared:
            raise ValueError('select exactly one SD or HPS context diagnostic')
        if usb_shared and any(hps_context[key] != package[key] for key in ('package_id', 'build_id')):
            raise ValueError('shared USB and package prefix identities differ')
    if hps_io is not None:
        if hps_context is None or fpga_identity is not None or not isinstance(hps_io, dict):
            raise ValueError('HPS I/O requires its separate compiled source-context diagnostic')
        validate_hps_io(hps_io, {'hps_io_hash': hps_io.get('hps_io_hash')})
    if type(configuration_storage) is not bool or (configuration_storage and
            (fpga_identity is None or not fpga_configuration or fpga_unready or fpga_status_only)):
        raise ValueError('stored configuration requires the complete FPGA configuration diagnostic')
    if cpu_mapping is not None:
        expected = {
            'format': 2, 'scope': 'pinned-tamago-el1-resources-excluded-v2', 'ram_base': 0x84000000, 'ram_bytes': 256 << 20,
            'control_base': 0x20010400, 'control_bytes': 256, 'dma_base': 0x94800000, 'dma_bytes': 8 << 20,
            'reader_base': 0x95000000 if reader_memory else 0, 'reader_bytes': (8 << 20 if _menu_prefix else 2 << 20) if reader_memory else 0,
            'firmware_base': 0x50000, 'firmware_bytes': 0x10000,
        }
        if (not configuration_storage or not isinstance(cpu_mapping, dict) or cpu_mapping != expected or
                any(type(cpu_mapping[key]) is not int for key in expected if key != 'scope')):
            raise ValueError('source-derived native CPU mapping contract and stored configuration required')
    if reader_memory is not None:
        if reader_prefix:
            validate_reader_memory = _load_sibling('hps_context').validate_reader_memory
            validate_reader_memory(dict(
                programming_profile='de25-embedded-hps-first-menu-prototype-v1',
                control_abi=fpga_identity['control_abi'], package_id=fpga_identity['package_id'], build_id=fpga_identity['build_id'],
            ), reader_memory)
        expected = {
            'format': 1, 'scope': 'sealed-cold-ddr-reader-memory-v1',
            'package_id': fpga_identity['package_id'] if fpga_identity else None,
            'build_id': fpga_identity['build_id'] if fpga_identity else None,
            'cpu_base': 0x95000000, 'bus_base': 0x95000000, 'bytes': 8192, 'arena_base': 0x95000000, 'arena_bytes': 2 << 20,
            'cpu_attributes': 'normal-uncached', 'lifetime': 'until-reboot', 'fpga_addressing': 'physical-identity-unqualified',
            'pattern': 'le32-xor-nano-golden-v1', 'pattern_sha256': hashlib.sha256(reader_pattern()).hexdigest(),
        }
        if not reader_prefix and (not configuration_storage or not isinstance(reader_memory, dict) or reader_memory != expected or
                any(type(reader_memory[key]) is not int for key in ('format', 'cpu_base', 'bus_base', 'bytes', 'arena_base', 'arena_bytes'))):
            raise ValueError('independently checked cold DDR reservation and stored configuration required')
    if computer is not None:
        fields = {
            'format', 'scope', 'package_id', 'build_id', 'control_map_sha256', 'handoff_sha256',
            'cpu_base', 'span', 'abi_minor', 'capabilities', 'hps_master', 'endpoint_sha256', 'wrapper_sha256',
        }
        if (not configuration_storage or reader_memory is None or fpga_unready or fpga_status_only or
                not isinstance(computer, dict) or set(computer) != fields or
                computer['scope'] != 'sealed-cold-computer-control-v1' or computer['hps_master'] is not False or
                computer['package_id'] != fpga_identity['package_id'] or computer['build_id'] != fpga_identity['build_id'] or
                computer['control_map_sha256'] != fpga_identity['map_sha256'] or
                any(type(computer[key]) is not int or computer[key] != value for key, value in
                    {'format': 1, 'cpu_base': 0x20010300, 'span': 32, 'abi_minor': 0, 'capabilities': 0x803}.items()) or
                any(not isinstance(computer[key], str) or not re.fullmatch('[0-9a-f]{64}', computer[key]) or
                    int(computer[key], 16) == 0 for key in ('handoff_sha256', 'endpoint_sha256', 'wrapper_sha256'))):
            raise ValueError('independently checked internal-RAM computer contract and contained SD configuration required')
    source_generation = _continuation.generation if continued else 4 if configuration_storage else 1
    controlled = not continued and (storage is not None or package is not None or configuration_storage or scratch_write is not None or fat_file is not None)
    if type(smmu_observe) is not bool or smmu_observe and (controlled or hps_context is not None or fpga_identity is not None):
        raise ValueError('SMMU observation requires its separate serial-only diagnostic')
    return {
        'selected_startup': selected_startup,
        'startup_stage': startup_stage,
        'mmu_expected': mmu_expected,
        'fat_file': fat_file,
        'scratch_write': scratch_write,
        'reader_prefix': reader_prefix,
        'continued': continued,
        'atf': atf,
        'hps_context': hps_context,
        'source_generation': source_generation,
        'controlled': controlled,
        'base_stages': base_stages,
    }


def _build_expected_stages(base_stages, opts, *, hps_io, fpga_identity, fpga_configuration,
                           fpga_status_only, fpga_unready, computer, computer_activity,
                           configuration_storage, sd_transfer_clock, storage, scratch_inspect,
                           usb_shared, reader_memory, smmu_observe, cpu_mapping, usb_control,
                           capability_observe):
    continued = opts['continued']
    hps_context = opts['hps_context']
    reader_prefix = opts['reader_prefix']
    controlled = opts['controlled']
    fat_file = opts['fat_file']
    scratch_write = opts['scratch_write']
    startup_stage = opts['startup_stage']

    if continued:
        base_stages = ()
    stages = base_stages
    if hps_context is not None:
        stages = base_stages[:-1] + ('hps_context',)
    if hps_io is not None:
        stages += ('hps_io_begin_0',) + tuple('hps_io_row_' + str(p) + '_' + str(i) for p in range(2) for i in range(164)) + (
            'hps_io_end_0', 'hps_io_begin_1', 'hps_io_end_1', 'hps_io_pass')
    if fpga_identity is not None:
        if fpga_configuration:
            stages += ('fpga_query', 'fpga_status')
        if reader_prefix:
            pass
        elif fpga_status_only:
            stages += ('fpga_status_closed',)
        elif fpga_unready:
            stages += ('fpga_unready',)
        elif computer is not None:
            if computer_activity:
                stages += tuple('computer_activity_' + phase for phase in ACTIVITY_PHASES)
            stages += ('master_stop', 'computer_control')
        else:
            stages += ('identity_open', 'identity_read')
            if fpga_configuration:
                stages += tuple('identity_access_' + str(i) + '_' + phase for i in range(1, 31) for phase in ('before', 'after'))
            stages += ('identity_close', 'identity_closed', 'fpga_identity')
    if configuration_storage and not continued:
        index = base_stages.index('provider') + 1
        stages = base_stages[:index] + ('sd_platform',) + base_stages[index:-1] + ('configuration_package',) + stages[len(base_stages) - 1:]
    elif controlled:
        suffix = (
            ((('sd_transfer_clock',) if sd_transfer_clock else ()) + tuple('fat_file_' + phase for phase in fat_file_trace.PHASES))
            if fat_file is not None else
            tuple('scratch_' + phase for phase in SCRATCH_WRITE_PHASES) if scratch_write is not None else
            ('storage', 'read', *(('scratch_plan',) if scratch_inspect else ()), 'contained', 'resumed', 'sd_pass')
            if storage is not None else
            ('package_probe', 'package_retained', 'package_contained', 'package_resumed', 'package_pass')
        )
        index = base_stages.index('provider') + 1
        source_stages = stages[len(base_stages) - 1:] if usb_shared else ()
        stages = base_stages[:index] + ('sd_platform',) + base_stages[index:-1] + source_stages + suffix
    if reader_prefix:
        index = stages.index('hps_context')
        stages = stages[:index] + ('menu_memory',) + stages[index:]
        stages += ('smmu', 'ddr_firewall') + tuple('ddr_region_' + str(i) for i in range(8)) + ('ddr_firewall_end',)
    elif reader_memory is not None:
        gate = ('computer_activity_initial' if computer_activity else 'master_stop') if computer is not None else 'identity_open'
        for before, added in (((gate, 'smmu'),) if continued else (('hps_context', 'reader_memory'), (gate, 'smmu'))):
            index = stages.index(before)
            stages = stages[:index] + (added,) + stages[index:]
        index = stages.index(gate)
        stages = stages[:index] + ('ddr_firewall',) + tuple('ddr_region_' + str(i) for i in range(8)) + ('ddr_firewall_end',) + stages[index:]
        if computer is None:
            index = stages.index('identity_closed')
            stages = stages[:index] + ('master_stop',) + stages[index:]
            stages += ('ddr_blocked',)
    if smmu_observe:
        index = base_stages.index('provider')
        stages = base_stages[:index] + ('smmu',) + stages[index:]
    if cpu_mapping is not None and not continued:
        index = stages.index('hps_context')
        stages = stages[:index] + ('cpu_mapping',) + stages[index:]
    if usb_control:
        index = stages.index('provider')
        stages = stages[:index] + ('usb_setup',) + stages[index:]
    if capability_observe:
        index = stages.index('usb_setup' if usb_control else 'provider')
        stages = stages[:index] + ('capability_smmu', 'capability') + stages[index:]
    loader_stages = () if continued else stages[:stages.index(startup_stage) + 1]
    return stages, loader_stages


def _observe_firmware_ram_line(ram, line, number, observed, report):
    rows = ram['records']
    if line.startswith('FES_NANO_RAM EXIT_CACHE'):
        progress = ram['runtime_startup']['records']
        error = runtime_startup.observe_exit(
            ram['exit_cache'], line, number,
            startup_valid=ram['valid'] and ram['runtime_startup']['valid'],
            runtime_phase=progress[-1]['phase'] if progress else None,
            exception=bool(ram['exceptions']), uboot_seen='uboot' in observed)
        if error:
            report['errors'].append(error)
            ram['valid'] = False
        return
    if line.startswith('FES_NANO_RAM RUNTIME'):
        decode = ram['decode_log']
        cache = ram['cache_maintenance']
        error = runtime_startup.observe(
            ram['runtime_startup'], line, number,
            startup_valid=ram['valid'], vendor_complete=ram['vendor_complete'],
            cache_complete=cache['valid'] and cache['complete'],
            logging_restored=decode['valid'] and decode['complete'] and decode['restored'] and not decode['failed'],
            exception=bool(ram['exceptions']), provider_seen='provider' in observed,
            sd_seen='sd_platform' in observed, uboot_seen='uboot' in observed,
            exit_cache_complete=ram['exit_cache']['valid'] and ram['exit_cache']['complete'])
        if error:
            report['errors'].append(error)
            ram['valid'] = False
        return
    if line.startswith('FES_NANO_RAM CACHE'):
        error = fault_status.observe_cache(
            ram['cache_maintenance'], line, number,
            guard_complete=ram['complete'],
            vendor_phase=ram['vendor_records'][-1]['phase'] if ram['vendor_records'] else None,
            decode=ram['decode_log'], exception=bool(ram['exceptions']))
        if error:
            report['errors'].append(error)
            ram['valid'] = False
            ram['vendor_complete'] = False
        return
    if line.startswith('FES_NANO_RAM DECODE'):
        inventory = ram['status_probe']
        ras = ram['ras_probe']
        error = fault_status.observe_decode(
            ram['decode_log'], line, number,
            guard_complete=ram['complete'],
            vendor_phase=ram['vendor_records'][-1]['phase'] if ram['vendor_records'] else None,
            exception=len(ram['exceptions']) == 1,
            fault_inventory_complete=inventory['valid'] and inventory['complete'] and ras['valid'] and ras['complete'])
        if error:
            report['errors'].append(error)
            ram['valid'] = False
            ram['vendor_complete'] = False
        return
    if line.startswith('FES_NANO_RAM RAS'):
        inventory = ram['status_probe']
        error = fault_status.observe_ras(
            ram['ras_probe'], line, number,
            exception=len(ram['exceptions']) == 1,
            inventory_complete=inventory['complete'] and inventory['valid'])
        if error:
            report['errors'].append(error)
        ram['valid'] = False
        ram['vendor_complete'] = False
        return
    if line.startswith('FES_NANO_RAM PROBE'):
        error = fault_status.observe(ram['status_probe'], line, number, exception=len(ram['exceptions']) == 1)
        if error:
            report['errors'].append(error)
        ram['valid'] = False
        ram['vendor_complete'] = False
        return
    if line.startswith('FES_NANO_RAM EXCEPTION'):
        fields = ('vector', 'esr', 'elr', 'far', 'spsr', 'r0', 'r1', 'r2', 'r3')
        fault = re.fullmatch('FES_NANO_RAM EXCEPTION ' +
                             ' '.join(name + r'=(?P<' + name + r'>[0-9a-f]{16})' for name in fields), line)
        if fault is None or int(fault['vector'], 16) > 15 or ram['exceptions']:
            report['errors'].append(f'malformed or repeated early exception at line {number}')
        else:
            ram['exceptions'].append(dict(line=number, **{name: int(fault[name], 16) for name in fields}))
        ram['valid'] = False
        ram['vendor_complete'] = False
        # An exception is terminal evidence, even without an explicit
        # diagnostic profile selection. It can never grant boot.
        report['errors'].append(f'early firmware exception at line {number}')
        return
    vendor = re.fullmatch(r'FES_NANO_RAM VENDOR phase=([a-z-]+)', line)
    if vendor:
        progress = ram['vendor_records']
        phase = vendor[1]
        decode = ram['decode_log']
        if (phase == 'nobits-cache-before' and (not decode['valid'] or not decode['records'] or decode['records'][-1]['phase'] != 'enabled') or
                phase == 'nobits-cache-after' and (not decode['valid'] or not decode['complete'] or not decode['restored'] or
                    not ram['cache_maintenance']['valid'] or not ram['cache_maintenance']['complete'])):
            ram['valid'] = False
            report['errors'].append(f'cache logging lifetime incomplete at line {number}')
        if (not ram['complete'] or len(progress) >= len(VENDOR_PHASES) or
                phase != VENDOR_PHASES[len(progress)] or 'uboot' in observed or
                phase != 'setup-after' and 'el3_capture_before' in observed or
                phase == 'setup-after' and 'el3_capture_after' not in observed):
            ram['valid'] = False
            report['errors'].append(f'out-of-order vendor startup marker at line {number}')
        if len(progress) < len(VENDOR_PHASES):
            progress.append(dict(phase=phase, line=number))
        ram['vendor_complete'] = ram['valid'] and decode['complete'] and decode['restored'] and tuple(r['phase'] for r in progress) == VENDOR_PHASES
        return
    match = re.fullmatch(r'FES_NANO_RAM (ENTRY|PASS|REJECT phase=([1-6]))', line)
    if match is None:
        ram['valid'] = False
        report['errors'].append(f'malformed firmware RAM marker at line {number}')
        return
    kind = match[1].split()[0].lower()
    if ('spl_atf' not in observed or any(k in observed for k in ('el3_capture_before', 'provider', 'uboot')) or
            len(rows) >= 2 or kind == 'entry' and rows or kind == 'pass' and [r['kind'] for r in rows] != ['entry']):
        ram['valid'] = False
        report['errors'].append(f'out-of-order firmware RAM marker at line {number}')
    if len(rows) < 2:
        rows.append(dict(kind=kind, line=number, phase=int(match[2]) if match[2] else None))
    ram['complete'] = ram['valid'] and [r['kind'] for r in rows] == ['entry', 'pass']


def _scan_boot_line_rule(line, number, build_id, stages, observed, report, *,
                         computer_activity, firmware_ram_trace, capability_observe, controlled):
    for name, pattern in RULES:
        match = pattern.fullmatch(line)
        if match is None:
            continue
        values = {
            key: value if key in TEXT else int(
                value,
                10 if key in DECIMAL or name in (
                    'reader_memory', 'menu_memory', 'master_stop', 'ddr_blocked', 'ddr_firewall',
                    'computer_control', 'hps_io_begin', 'hps_io_end', 'cpu_mapping',
                ) and key == 'generation' else 16,
            )
            for key, value in match.groupdict().items()
        }
        if name == 'computer_control' and not computer_activity and values['execution_observed'] == 0:
            # Preserve the already retained control-only record shape.
            del values['execution_observed']
        if name == 'owned':
            name = values['phase']
        calls = report['affinity_calls']
        if firmware_ram_trace or calls['records']:
            if name == 'before-entry' and not (calls['valid'] and calls['initial_complete']):
                report['errors'].append(f'incomplete initial affinity calls at line {number}')
            if name == 'live' and not (calls['valid'] and calls['complete']):
                report['errors'].append(f'incomplete late affinity calls at line {number}')
        progress = report['loader_progress']
        if firmware_ram_trace or progress['records']:
            if name == 'before-entry' and (not progress['valid'] or
                    tuple(row['phase'] for row in progress['records']) != loader_progress.PHASES[:-1]):
                report['errors'].append(f'incomplete loader progress before owned observation at line {number}')
            if name == 'after-remove' and not (progress['valid'] and progress['complete']):
                report['errors'].append(f'incomplete loader progress before late handoff at line {number}')
        if name == 'smmu' and capability_observe and 'provider' not in observed:
            name = 'capability_smmu'
        if name == 'identity_transition':
            name = 'identity_' + values['phase']
        if name == 'el3_capture':
            name += '_' + values['phase']
        if name == 'spl_barrier':
            name += '_' + values['phase']
        if name == 'spl_atf_step':
            name = 'spl_atf_' + values['phase'].replace('-', '_')
        if name == 'identity_access':
            name = 'identity_access_' + str(values['ordinal']) + '_' + values['phase']
        if name == 'computer_activity':
            name += '_' + values['phase']
        if name == 'ddr_region':
            name += '_' + str(values['index'])
        if name in ('hps_io_begin', 'hps_io_end'):
            name += '_' + str(values['part'])
        if name == 'hps_io_row':
            name += '_' + str(values['pass']) + '_' + str(values['index'])
        ram = report['firmware_ram_trace']
        if name in ('usb_setup', 'provider', 'sd_platform') and (firmware_ram_trace or ram['records'] or ram['runtime_startup']['records']):
            progress = ram['runtime_startup']
            if not progress['valid'] or not progress['records'] or progress['records'][-1]['phase'] != 'owned-before':
                report['errors'].append(f'platform observation outside cold runtime setup at line {number}')
        if name == 'sd_platform' and not controlled:
            if ('sd_platform' in observed or not report['records'] or report['records'][-1]['stage'] != 'provider' or
                    values != {'setup': 0, 'ready': 0}):
                report['errors'].append(f'unexpected SD authority at line {number}')
            observed[name] = values
            break
        index = len(report['records'])
        if index >= len(stages) or name != stages[index]:
            report['errors'].append(f'out-of-order or duplicate {name} at line {number}')
        if 'id' in values and (values['id'] != build_id or line.count('-fes-nano-') > 1):
            report['errors'].append(f'build identity mismatch at line {number}')
        if name in ('capability', 'capability_smmu') and name in observed:
            report['errors'].append('duplicate boot capability observation at line ' + str(number))
        if name == 'smmu' and capability_observe and 'smmu' not in stages:
            report['errors'].append('unexpected post-boot SMMU observation at line ' + str(number))
        row = {'stage': name, 'line': number, 'values': values}
        report['records'].append(row)
        observed.setdefault(name, values)
        break
    else:
        if (line.startswith((
                'U-Boot ', 'FES_NANO_', 'FES_ENTRY', 'FES_NATIVE_GO_PROBE', 'FES_STORAGE_PROBE', 'FES_SD_PACKAGE_PROBE',
                'FES_NATIVE_HPS_CONTEXT', 'FES_NATIVE_HPS_IO', 'FES_NATIVE_USB', 'FES_NATIVE_CPU_MAPPING',
                'FES_NATIVE_FPGA_IDENTITY', 'FES_NATIVE_FPGA_UNREADY', 'FES_NATIVE_FPGA_STATUS',
                'FES_NATIVE_FPGA_PROGRAMMED', 'FES_NATIVE_FPGA_WINDOW_', 'FES_NATIVE_COMPUTER_CONTROL',
                'FES_NATIVE_COMPUTER_ACTIVITY', 'Trying to boot from ', 'DRAM:', 'SOCFPGA_AGILEX5 #')) or
                line.startswith('NOTICE:') and 'FES_NANO_' in line):
            report['errors'].append(f'malformed or unexpected probe marker at line {number}')


def _scan_boot_lines(lines, build_id, stages, observed, report, opts, *,
                     computer_activity, firmware_ram_trace, capability_observe):
    startup_stage = opts['startup_stage']
    mmu_expected = opts['mmu_expected']
    controlled = opts['controlled']

    for number, line in enumerate(lines, 1):
        line = line.rstrip('\r')
        if line.startswith('Hit any key to stop autoboot:') and (
                startup_stage != 'autoboot' or not dict(RULES)['autoboot'].fullmatch(line)):
            report['errors'].append(f'unexpected or interrupted autoboot countdown at line {number}')
        mmu_line = re.sub(r'^NOTICE:\s*', '', line)
        if mmu_line.startswith('FES_NANO_EL3_MMU'):
            ram = report['firmware_ram_trace']
            error = mmu_trace.observe(
                report['firmware_mmu_trace'], mmu_line, number, mmu_expected,
                startup_complete=ram['runtime_startup']['complete'],
                exit_cache_complete=ram['exit_cache']['complete'],
                uboot_seen='uboot' in observed, prior_valid=not report['errors'])
            if error:
                report['errors'].append(error)
            continue
        if ('FES_' in line and re.search(r'\b(?:REJECT|FAIL|EXCEPTION)\b', line)) or line.startswith(('panic:', 'fatal error:')):
            report['errors'].append(f'failure marker at line {number}')
        if line.startswith('FES_NANO_CALL'):
            progress = report['loader_progress']['records']
            error = call_trace.observe(
                report['affinity_calls'], line, number,
                boot_seen='boot' in observed,
                loader_phase=progress[-1]['phase'] if progress else None,
                late_seen='after-remove' in observed, live_seen='live' in observed,
                prior_valid=not report['errors'])
            if error:
                report['errors'].append(error)
            continue
        if line.startswith('FES_NANO_LOADER'):
            calls = report['affinity_calls']
            after = re.fullmatch(r'FES_NANO_LOADER phase=cpu([0-3])-after', line)
            if after and (firmware_ram_trace or calls['records']) and (
                    not calls['valid'] or len(calls['records']) != (int(after[1]) + 1) * len(call_trace.PHASES)):
                report['errors'].append(f'incomplete affinity call before loader return at line {number}')
            error = loader_progress.observe(
                report['loader_progress'], line, number,
                boot_seen='boot' in observed, memory_seen='memory' in observed,
                owned_seen='before-entry' in observed,
                later_handoff_seen='after-remove' in observed,
                prior_valid=not report['errors'])
            if error:
                report['errors'].append(error)
            continue
        if line.startswith('FES_NANO_RAM'):
            _observe_firmware_ram_line(report['firmware_ram_trace'], line, number, observed, report)
            continue
        if 'FES_NANO_EL3_CAPTURE phase=before ' in line:
            ram = report['firmware_ram_trace']
            if (firmware_ram_trace or ram['records']) and not ram['complete']:
                report['errors'].append(f'incomplete firmware RAM guard trace before vendor capture at line {number}')
        if line.startswith('U-Boot ') and not line.startswith('U-Boot SPL'):
            ram = report['firmware_ram_trace']
            if mmu_expected is not None and not report['firmware_mmu_trace']['complete']:
                report['errors'].append('incomplete selected EL3 MMU transition before U-Boot')
            if (firmware_ram_trace or ram['records'] or ram['vendor_records']) and not ram['vendor_complete']:
                report['errors'].append(f'incomplete vendor startup trace before U-Boot at line {number}')
            if (firmware_ram_trace or ram['records'] or ram['runtime_startup']['records']) and not ram['runtime_startup']['complete']:
                report['errors'].append(f'incomplete cold runtime startup trace before U-Boot at line {number}')
        _scan_boot_line_rule(
            line, number, build_id, stages, observed, report,
            computer_activity=computer_activity,
            firmware_ram_trace=firmware_ram_trace,
            capability_observe=capability_observe,
            controlled=controlled,
        )


def _verify_core_observations(observed, report, require, owner_seed, opts, *,
                              usb_control, cpu_mapping, hps_io, capability_observe):
    atf = opts['atf']
    hps_context = opts['hps_context']
    source_generation = opts['source_generation']
    first = observed.get('initial')
    scope = observed.get('scope')
    seal = observed.get('spl_handoff')
    matched_owner = opts['matched_owner']

    if first:
        require(first['valid'] == 1 and first['kind'] in (0, 2, 3, 4) and not first['cause'] & ~0x03000005,
                'initial cold proof rejected')
        require(first['per0'] & (MASTER_RESET & ~SD_RESET) == MASTER_RESET & ~SD_RESET and
                first['bridge'] & BRIDGES == BRIDGES and not first['release'] & BRIDGES,
                'initial master/bridge/release scope differs')
    if scope:
        core = scope['core']
        require(core in (0, 2) and scope['mpidr'] & AFFINITY_MASK == core << 8 and not scope['timeouts'],
                'primary CPU or reset timeout scope differs')
        if first:
            spares = BRIDGES ^ (1 << core)
            require(scope['cause'] == first['cause'] and scope['release'] == first['release'] == 0 and
                    scope['cpus'] & spares == spares and first['cpus'] & spares == spares,
                    'first/fresh CPU scope differs')
    if seal:
        require(seal['epoch'] > 0 and seal['owner'] == (owner_seed ^ seal['epoch']) | 1,
                'SPL owner/epoch differs from matched chain')
        require(seal['per0'] & MASTER_RESET == MASTER_RESET and seal['bridge'] & BRIDGES == BRIDGES and
                not seal['sd'] & SD_BUSY, 'SPL containment or SD drain differs')
    capture = observed.get('el3_capture_before')
    if 'spl_atf' in observed:
        v = observed['spl_atf']
        require(atf is not None, 'unexpected loaded BL31 handoff observation')
        if atf is not None:
            require(all(v[key] == atf[key] for key in ('target', 'bl32', 'bl33', 'fdt', 'bytes', 'sha256')),
                    'loaded BL31 target, arguments or bytes differ from checked build')
            require(not v['params'] & 7 and atf['params_base'] <= v['params'] <= atf['params_base'] + atf['params_bytes'] - 64 and
                    0x1000 <= v['cold'] <= 0x40000 - 0xe0 and not v['cold'] & 7 and v['cookie'] == 0x464e433200000002,
                    'SPL ATF parameter or cold-record address differs')
            require(v['el'] == 3 and not v['sctlr'] & 5 and v['daif'] == 0x3c0 and scope is not None and v['mpidr'] == scope['mpidr'],
                    'SPL ATF CPU state differs from final handoff scope')
            report['atf_observation'] = dict(v)
    if capture:
        require(0x1000 <= capture['pointer'] <= 0x40000 - 0xe0 and not capture['pointer'] & 7 and
                capture['cookie'] == 0x464e433200000002, 'secure cold-capture arguments differ')
        if atf is not None:
            branch = observed.get('spl_atf')
            require(branch is not None and capture['pointer'] == branch['cold'] and capture['cookie'] == branch['cookie'],
                    'secure capture differs from final SPL arguments')
    if 'el3_capture_after' in observed:
        require(capture is not None and observed['el3_capture_after'] == dict(capture, phase='after'),
                'secure cold-capture return changed arguments')
    if 'provider' in observed:
        provider = observed['provider']
        require(provider['provider'] == 1 and provider['result'] == 0 and provider['bridge'] & BRIDGES == BRIDGES,
                'secure provider proof rejected')
    for smmu_stage, smmu_report in (('capability_smmu', 'capability_boot_smmu'), ('smmu', 'smmu_observation')):
        if smmu_stage not in observed:
            continue
        v = observed[smmu_stage]
        secure = bool(v['s_idr1'] & (1 << 31))
        identified = bool(v['idr0'] and v['idr0'] != 0xffffffff and
                          all(v[key] != 0xffffffff for key in ('idr1', 'aidr', 's_idr1')))
        settled = (v['cr0'] == v['ack'] and not v['gbpa'] & (1 << 31) and
                   (not secure or v['s_cr0'] == v['s_ack'] and not v['s_gbpa'] & (1 << 31) and not v['s_init']))
        clear = (identified and settled and not any(v[key] for key in ('cr0', 'gbpa', 'agbpa')) and
                 (not secure or not any(v[key] for key in ('s_cr0', 's_gbpa', 's_agbpa'))))
        require(v['status'] == 0 and v['reads'] == (26 if secure else 16), 'SMMU observation failed or has wrong read count')
        require(secure or not any(v[key] for key in ('s_cr0', 's_ack', 's_init', 's_gbpa', 's_agbpa')),
                'SMMU observation accessed an absent secure control bank')
        require(v['identified'] == int(identified) and v['settled'] == int(settled) and
                v['bypass_controls_clear'] == int(clear), 'SMMU control interpretation differs from its raw registers')
        report[smmu_report] = dict(v, secure_implemented=secure, access_qualified=False)
    if capability_observe and 'smmu' in observed and 'capability_smmu' in observed:
        require(all(observed['smmu'][key] == observed['capability_smmu'][key] for key in ('idr0', 'idr1', 'aidr', 's_idr1')), 'SMMU identity changed after boot')
    if 'capability' in observed:
        require(capability_observe, 'unexpected capability observation')
        v = observed['capability']
        report['errors'].extend(capability_trace.errors(v, observed.get('capability_smmu'), matched_owner, seal['epoch'] if seal is not None else None))
        report['capability_observation'] = dict(v, access_qualified=False, SDM_remap_stage_resolved=False, DMA_access_granted=False)
    for phase in ('before-entry', 'after-remove'):
        if phase in observed:
            value = observed[phase]
            require(value['status'] == 0 and value['flags'] == OWNED_FLAGS and value['generation'] == 1 and
                    seal is not None and value['owner'] == seal['owner'], f'{phase} owner/flags/generation differs')
    if 'live' in observed:
        live = observed['live']
        require(scope is not None and live['affinity'] == scope['core'] << 8 and live['counter'] == 400000000 and
                all(live['cpu' + str(i)] == (0 if i == scope['core'] else 1) for i in range(4)),
                'native CPU/counter scope differs')
        require(live['per0'] & MASTER_RESET == MASTER_RESET and live['bridge'] & BRIDGES == BRIDGES,
                'native master/bridge scope differs')
    if hps_context is not None and 'hps_context' in observed:
        value = observed['hps_context']
        require(all(value[key] == hps_context[key] for key in ('sha256', 'package_id', 'build_id')),
                'native HPS source context differs')
        require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation,
                'native HPS source-context owner/generation differs')
    if 'usb_setup' in observed:
        require(usb_control and observed['usb_setup'] == {'status': 0, 'board_error': 0, 'platform_error': 0},
                'USB secure setup failed or was not selected')
    if cpu_mapping is not None and 'cpu_mapping' in observed:
        value = observed['cpu_mapping']
        require(all(value[key] == cpu_mapping[key] for key in cpu_mapping if key not in ('format', 'scope')),
                'native CPU resources differ from their compiled source')
        require(value['el'] == 1 and value['sctlr'] & 0x1005 == 0x1005 and not value['sctlr'] & (3 << 24 | 1 << 19 | 2) and
                value['tcr'] == 0x200003519 and value['root'] == cpu_mapping['ram_base'] + 0x4000 and value['mair'] == 0x44ff00 and
                2 <= value['mmfr0'] & 15 <= 6 and (value['mmfr0'] >> 28) & 15 <= 1,
                'native CPU translation state differs from the pinned contract')
        require(scope is not None and value['mpidr'] & AFFINITY_MASK == scope['mpidr'] & AFFINITY_MASK and
                matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation,
                'native CPU resource observation lost CPU or secure ownership')
        require(0 < value['reads'] <= 16384 and 0 < value['translations'] <= 16384 and int(value['descriptor_sha256'], 16) != 0 and
                value['bytes'] == sum(cpu_mapping[key] for key in ('ram_bytes', 'control_bytes', 'dma_bytes', 'reader_bytes', 'firmware_bytes')),
                'native CPU mapping observation is incomplete or exceeds its bound')
        report['cpu_mapping_observation'] = dict(value, scope='EL1-resource-mapping-and-firmware-exclusion-only', runtime_admission=False)
    if hps_io is not None:
        for part in range(2):
            for kind in ('begin', 'end'):
                value = observed.get('hps_io_' + kind + '_' + str(part))
                if value is None:
                    continue
                require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == 1,
                        'HPS I/O secure ownership changed')
                require(value['count'] == 164 and value['busy'] == 0 if kind == 'begin' else
                        value['status'] == 0 and value['reads'] == 328 and value['error'] == 0,
                        'HPS I/O secure observation failed or is incomplete')
        for p in range(2):
            for index, row in enumerate(hps_io['registers']):
                value = observed.get('hps_io_row_' + str(p) + '_' + str(index))
                if value is not None:
                    require(value['offset'] == row['offset'] and value['expected'] == value['observed'] == row['value'],
                            'HPS I/O register differs from the sealed compiled handoff')
        value = observed.get('hps_io_pass')
        if value is not None:
            require(value['map_sha256'] == context_digest(hps_io) and value['count'] == 164 and value['reads'] == 328 and
                    matched_owner is not None and value['owner'] == matched_owner and value['generation'] == 1,
                    'native HPS I/O result differs from the compiled map or scope')


def _verify_fpga_and_memory(observed, report, require, opts, *,
                            fpga_identity, fpga_status_only, fpga_unready, reader_memory, _menu_prefix):
    matched_owner = opts['matched_owner']
    source_generation = opts['source_generation']

    if fpga_identity is not None:
        value = observed.get('fpga_status')
        if value:
            ready = (value['state'] == 0 and bool(value['pins'] & (1 << 31)) and
                     value['soft'] & 3 == 3 and not value['soft'] & 8)
            require(value['status'] == 0 and value['words'] == 6 and
                    all(0 <= value[key] <= 0xffffffff for key in ('state', 'version', 'pins', 'soft', 'error_location', 'error_details')),
                    'SDM configuration response is incomplete or invalid')
            require(value['ready'] == int(ready) and (fpga_status_only or ready == (not fpga_unready)),
                    'SDM configuration readiness differs from selected diagnostic')
        value = observed.get('fpga_unready')
        if value:
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == 1,
                    'unready probe lost original closed owner/generation')
        value = observed.get('fpga_status_closed')
        if value:
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == 1 and
                    'fpga_status' in observed and value['ready'] == observed['fpga_status']['ready'],
                    'configuration-only query lost original closed scope or readiness')
        offsets = (0, 4, 8, 12, 16, 20, 24, 28, 32, 64, 68, 72, 76, 56, 60)
        expected = (
            0x46455345, 0x10000, fpga_identity['control_abi'],
            *((int(fpga_identity['build_id'], 16) >> (32 * i)) & 0xffffffff for i in range(4)),
            0, 0, 0, 0, 0, 0, 0, 0,
        )
        for row in report['records']:
            if not row['stage'].startswith('identity_access_'):
                continue
            access = row['values']
            ordinal = access['ordinal']
            index = (ordinal - 1) % 15
            require(1 <= ordinal <= 30 and access['offset'] == offsets[index] and
                    access['value'] == (expected[index] if access['phase'] == 'after' else 0),
                    'FPGA register access offset/order/value differs')
        for phase, generation, reset in (('open', source_generation, 15), ('read', source_generation + 1, 13), ('close', source_generation + 1, 13), ('closed', source_generation + 2, 15)):
            value = observed.get('identity_' + phase)
            if value:
                require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == generation and
                        value['reset'] == reset and value['base'] == fpga_identity['cpu_base'],
                        'FPGA identity transition lost owned control/data scope: ' + phase)
        value = observed.get('fpga_identity')
        if value:
            require(all(value[key] == fpga_identity[key] for key in ('package_id', 'build_id', 'map_sha256')) and
                    value['abi'] == fpga_identity['control_abi'] and value['base'] == fpga_identity['cpu_base'],
                    'live FPGA identity differs from the compiled package/control map')
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation + 2,
                    'FPGA identity returned outside the same closed owner')
    if reader_memory is not None:
        firewall = observed.get('ddr_firewall')
        end = observed.get('ddr_firewall_end')
        if firewall:
            require(firewall['status'] == 0 and firewall['mpfe_reset'] == 0 and firewall['reads'] == 66 and firewall['base'] == 0x95000000 and firewall['bytes'] == reader_memory['bytes'],
                    'DDR firewall sample failed or changed the fixed window')
            require(matched_owner is not None and firewall['owner'] == matched_owner and firewall['generation'] == source_generation and firewall['reset'] == 15,
                    'DDR firewall observation lost closed ownership')
        regions = [observed.get('ddr_region_' + str(i)) for i in range(8)]
        if firewall and end and all(r is not None for r in regions):
            known = not firewall['enable'] & ~255
            covered = False
            for r in regions:
                first = r['base'] | (r['baseext'] << 32)
                last = r['limit'] | (r['limitext'] << 32)
                enabled = bool(firewall['enable'] & (1 << r['index']))
                known = known and all(0 <= r[key] <= 0xffffffff for key in ('base', 'baseext', 'limit', 'limitext')) and not (
                    r['base'] & 0xffff or r['limit'] & 0xffff != 0xffff or (r['baseext'] | r['limitext']) & ~255 or enabled and first > last)
                covered = covered or enabled and first <= 0x95000000 and last >= 0x95000000 + reader_memory['bytes'] - 1
            covered = bool(known and covered)
            require(end['layout_known'] == int(known) and end['window_covered'] == int(covered),
                    'DDR firewall interpretation differs from its raw region words')
            report['ddr_firewall_observation'] = dict(firewall, regions=regions, layout_known=bool(known), window_covered=covered, access_qualified=False)
        value = observed.get('menu_memory') if _menu_prefix else observed.get('reader_memory')
        if value and _menu_prefix:
            require(all(value[key] == reader_memory[key] for key in ('cpu_base', 'bytes', 'slots', 'slot_bytes')) and
                    value['map_sha256'] == context_digest(reader_memory) and
                    value['initial_sha256'] == hashlib.sha256(bytes(8 << 20)).hexdigest(),
                    'menu publication differs from its complete zeroed sealed arena')
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation,
                    'menu publication changed closed owner/generation')
            report['menu_memory_observation'] = dict(value, fpga_access_qualified=False, memory_released=False)
        elif value:
            require(all(value[key] == reader_memory[key] for key in ('cpu_base', 'bus_base', 'bytes', 'arena_bytes', 'pattern_sha256')) and
                    value['map_sha256'] == context_digest(reader_memory), 'DDR reservation differs from its sealed map/pattern')
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation,
                    'DDR reservation changed closed owner/generation')
            report['reader_memory_observation'] = dict(value, fpga_access_qualified=False)
        value = observed.get('master_stop')
        if value:
            require(value['status'] == 0 and value['reader_reads'] == 88 and value['reader_polls'] == 1 and
                    value['disable'] == 0 and value['probe_polls'] == 2 and value['cancel'] == 0 and value['complete'] == 1,
                    'cold DDR idle master stop failed or differs from the fixed recipe')
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation + 1 and value['reset'] == 13,
                    'master stop lost the matched open control/held data scope')
            report['master_stop_observation'] = dict(value, physical_ddr_drain_qualified=False)
        value = observed.get('ddr_blocked')
        if value:
            require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation + 2,
                    'DDR access block lost the reclosed identity owner/generation')


def _verify_storage_and_computer(observed, report, require, opts, *,
                                 storage, package, scratch_inspect, sd_transfer_clock,
                                 configuration_storage, fpga_identity, computer, computer_activity):
    matched_owner = opts['matched_owner']
    source_generation = opts['source_generation']
    controlled = opts['controlled']
    fat_file = opts['fat_file']
    scratch_write = opts['scratch_write']

    if controlled:
        if 'sd_platform' in observed:
            require(observed['sd_platform'] == {'setup': 1, 'ready': 1}, 'controlled SD setup rejected')
        if configuration_storage and 'configuration_package' in observed:
            value = observed['configuration_package']
            require(matched_owner is not None and value['owner'] == matched_owner and value['sd_generation'] == source_generation and
                    value['package_id'] == fpga_identity['package_id'], 'stored configuration package/owner/generation differs')
        phases = (('read', 'contained', 'resumed', 'sd_pass') if storage is not None else
                  ('package_retained', 'package_contained', 'package_resumed', 'package_pass'))
        for phase, generation in zip(phases, (3, 4, 6, 7)):
            if phase in observed:
                value = observed[phase]
                require(matched_owner is not None and value['owner'] == matched_owner and value['sd_generation'] == generation,
                        f'{phase} SD owner/generation differs')
                if storage is not None and phase in ('read', 'resumed'):
                    require(value['bytes'] == storage['bytes'] and value['sha256'] == storage['sha256'],
                            f'{phase} recovery manifest differs')
                if package is not None:
                    require(all(value[key] == package[key] for key in ('package_id', 'payload_sha256')),
                            f'{phase} retained package identity differs')
                    for key in ('payload_bytes', 'build_id'):
                        if key in value:
                            require(value[key] == package[key], f'{phase} package {key} differs')
        if 'read' in observed:
            require(observed['read']['sectors'] > 0 and int(observed['read']['cid'], 16) > 0,
                    'SD card identity/capacity absent')
        if 'scratch_plan' in observed:
            def unique(pairs):
                result = {}
                for key, value in pairs:
                    if key in result:
                        raise ValueError('duplicate scratch plan field')
                    result[key] = value
                return result
            try:
                p = checked_scratch_plan(json.loads(observed['scratch_plan']['plan'], object_pairs_hook=unique))
                read = observed.get('read', {})
                valid = (scratch_inspect and p['cid'] == read.get('cid') and p['sectors'] == read.get('sectors'))
                require(valid, 'scratch inspection plan differs from the observed card or bounded format')
                if valid:
                    report['scratch_plan'] = p
            except (ValueError, TypeError, RecursionError):
                require(False, 'malformed scratch inspection plan')
        if fat_file is not None:
            selected = observed.get('sd_transfer_clock')
            if selected is not None:
                require(selected['hz'] == sd_transfer_clock == 25000000 and selected['owner'] == matched_owner and selected['sd_generation'] == 3,
                        'SD transfer clock selection or owner/generation differs')
            for phase, generation in zip(fat_file_trace.PHASES, fat_file_trace.GENERATIONS):
                value = observed.get('fat_file_' + phase)
                if value is not None:
                    size, digest = fat_file_trace.content(fat_file['path'], phase)
                    require(value['owner'] == matched_owner and value['sd_generation'] == generation,
                            f'FAT file {phase} owner/generation differs')
                    require(value['cid'] == fat_file['cid'] and value['sectors'] == fat_file['sectors'] and
                            value['path'] == fat_file['path'] and value['bytes'] == size and value['sha256'] == digest,
                            f'FAT file {phase} card, path or contents differs')
        if scratch_write is not None:
            for phase, generation in zip(SCRATCH_WRITE_PHASES, (3, 3, 4, 6, 7)):
                value = observed.get('scratch_' + phase)
                if value is not None:
                    require(value['owner'] == matched_owner and value['sd_generation'] == generation,
                            f'scratch {phase} owner/generation differs')
                    require(value['cid'] == scratch_write['cid'] and value['sectors'] == scratch_write['sectors'] and
                            value['lba'] == scratch_write['sectors'] - 8 and value['count'] == 8 and value['sha256'] == SCRATCH_PATTERN_SHA256,
                            f'scratch {phase} card, bounds or pattern differs')
    if computer is not None and 'computer_control' in observed:
        value = observed['computer_control']
        require(all(value[key] == computer[key] for key in ('package_id', 'build_id')) and
                value['base'] == computer['cpu_base'] and value['map_sha256'] == context_digest(computer),
                'native computer control differs from the compiled package/map')
        require(matched_owner is not None and value['owner'] == matched_owner and value['generation'] == source_generation + 2,
                'native computer control returned outside the same reclosed owner/generation')
        require(value.get('execution_observed', 0) == int(computer_activity), 'native computer execution claim differs from the checked probe')
        report['computer_control_observation'] = dict(value, command_cycle_reported=True,
                                                      execution_observed=False, runtime_admission=False)
    activity = []
    if computer_activity:
        for phase in ACTIVITY_PHASES:
            value = observed.get('computer_activity_' + phase)
            if value is not None:
                require(value['fetches'] <= 0xffffffff and value['address'] <= 0xffff, 'computer fetch observation exceeds its register width')
                activity.append(value)
        if len(activity) == len(ACTIVITY_PHASES):
            for first, last in zip(activity, activity[1:]):
                delta = (last['fetches'] - first['fetches']) & 0xffffffff
                # The bounded five-second source runs at at most 100 MHz.
                # A half-range jump cannot be legitimate rollover progress.
                require(delta < 1 << 31, 'computer fetch observation reset or regressed')
                if last['phase'] in ('run', 'relaunch'):
                    require(delta > 0, 'computer fetch bus did not advance after Run')
                elif last['phase'].endswith('-held'):
                    require(delta == 0 and first['address'] == last['address'], 'computer fetch bus continued while held')
    return activity


def _finalize_boot_report(report, observed, stages, loader_stages, tail, opts, activity, *,
                          sd_transfer_clock, hps_io, computer_activity):
    fat_file = opts['fat_file']
    scratch_write = opts['scratch_write']
    names = tuple(row['stage'] for row in report['records'])
    report['loader_ready'] = not opts['continued'] and not report['errors'] and names[:len(loader_stages)] == loader_stages
    report['complete'] = not report['errors'] and names == stages and not tail
    if fat_file is not None:
        report['fat_file_observation'] = {
            'expected_plan': fat_file,
            'requested_transfer_clock_hz': sd_transfer_clock,
            'writes_possible_after_ready': 'fat_file_ready' in observed,
            'created_record_present': 'fat_file_created' in observed,
            'updated_record_present': 'fat_file_updated' in observed,
            'final_sd_contained': report['complete'], 'complete': report['complete'],
            'independent_recovery_readback': False, 'power_loss_qualification': False, 'ordinary_admission': False,
        }
    if scratch_write is not None:
        report['scratch_write_observation'] = {
            'expected_plan': scratch_write, 'pattern_sha256': SCRATCH_PATTERN_SHA256,
            'writes_possible_after_verified': 'scratch_verified' in observed, 'written_record_present': 'scratch_written' in observed,
            'final_sd_contained': report['complete'], 'complete': report['complete'],
            'independent_recovery_readback': False, 'filesystem_write_qualification': False, 'ordinary_admission': False,
        }
    if hps_io is not None:
        report['hps_io_observation'] = {
            'complete': report['complete'], 'map_sha256': context_digest(hps_io),
            'registers': 164, 'reads': sum(row['stage'].startswith('hps_io_row_') for row in report['records']),
            'runtime_admission': False,
        }
    if computer_activity:
        report['computer_activity'] = {
            'complete': report['complete'], 'kind': 'z80-instruction-fetch-bus',
            'counter_bits': 32, 'samples': activity, 'runtime_admission': False,
        }
        if 'computer_control_observation' in report:
            report['computer_control_observation']['execution_observed'] = report['complete']
    report['last_checkpoint'] = names[-1] if names else None
    return report


def decode_native_boot(data, build_id, owner_seed, *, storage=None, scratch_inspect=False, scratch_write=None, fat_file=None, sd_transfer_clock=0, package=None, hps_context=None, hps_io=None, fpga_identity=None,
                       fpga_configuration=False, fpga_unready=False, fpga_status_only=False, configuration_storage=False,
                       smmu_observe=False, reader_memory=None, computer=None, computer_activity=False, cpu_mapping=None, capture_trace=True, atf=None, usb_control=False, usb_shared=False, firmware_ram_trace=False, firmware_mmu=None, boot_startup=None, capability_observe=False, _continuation=None, _menu_prefix=False):
    """Retain partial progress, but qualify only one ordered, coherent boot.

    A bare prompt need not end in a newline. Other incomplete lines are held
    until their newline arrives, so fragmented UART reads cannot grant proof.
    Completion means the serial probe reported its handoff, not core loading,
    active-device drain, signed boot or independent memory qualification.
    """
    opts = _validate_boot_options(
        data, build_id, owner_seed, storage, scratch_inspect, scratch_write, fat_file,
        sd_transfer_clock, package, hps_context, hps_io, fpga_identity,
        fpga_configuration, fpga_unready, fpga_status_only, configuration_storage,
        smmu_observe, reader_memory, computer, computer_activity, cpu_mapping,
        capture_trace, atf, usb_control, usb_shared, firmware_ram_trace, firmware_mmu,
        boot_startup, capability_observe, _continuation, _menu_prefix,
    )
    stages, loader_stages = _build_expected_stages(
        opts['base_stages'], opts,
        hps_io=hps_io, fpga_identity=fpga_identity, fpga_configuration=fpga_configuration,
        fpga_status_only=fpga_status_only, fpga_unready=fpga_unready,
        computer=computer, computer_activity=computer_activity,
        configuration_storage=configuration_storage, sd_transfer_clock=sd_transfer_clock,
        storage=storage, scratch_inspect=scratch_inspect, usb_shared=usb_shared,
        reader_memory=reader_memory, smmu_observe=smmu_observe, cpu_mapping=cpu_mapping,
        usb_control=usb_control, capability_observe=capability_observe,
    )
    report = {
        'records': [], 'errors': [], 'loader_ready': False, 'complete': False,
        'last_checkpoint': None, 'core_load_acceptance': False,
        'loader_progress': loader_progress.state(),
        'affinity_calls': call_trace.state(), 'firmware_mmu_trace': mmu_trace.state(),
        'firmware_ram_trace': {
            'records': [], 'complete': False, 'valid': True,
            'vendor_records': [], 'vendor_complete': False, 'exceptions': [],
            'status_probe': fault_status.state(), 'ras_probe': fault_status.ras_state(),
            'decode_log': fault_status.decode_state(), 'cache_maintenance': fault_status.cache_state(),
            'runtime_startup': runtime_startup.state(), 'exit_cache': runtime_startup.exit_state(),
        },
    }
    if boot_startup is not None:
        report['startup_policy'] = dict(opts['selected_startup'])
    if len(data) > MAX_BYTES:
        report['errors'].append('capture exceeds byte bound')
        return report
    raw = data.encode() if isinstance(data, str) else bytes(data)
    if len(raw) > MAX_BYTES:
        report['errors'].append('capture exceeds byte bound')
        return report
    lines = raw.decode(errors='replace').split('\n')
    tail = lines.pop()
    if re.fullmatch('SOCFPGA_AGILEX5 # (?:fesboot)?', tail):
        lines.append(tail)
    observed = {}
    _scan_boot_lines(
        lines, build_id, stages, observed, report, opts,
        computer_activity=computer_activity,
        firmware_ram_trace=firmware_ram_trace,
        capability_observe=capability_observe,
    )

    def require(condition, reason):
        if not condition:
            report['errors'].append(reason)

    seal = observed.get('spl_handoff')
    opts['matched_owner'] = seal['owner'] if seal is not None else _continuation.owner if opts['continued'] else None
    _verify_core_observations(
        observed, report, require, owner_seed, opts,
        usb_control=usb_control, cpu_mapping=cpu_mapping, hps_io=hps_io,
        capability_observe=capability_observe,
    )
    _verify_fpga_and_memory(
        observed, report, require, opts,
        fpga_identity=fpga_identity, fpga_status_only=fpga_status_only,
        fpga_unready=fpga_unready, reader_memory=reader_memory, _menu_prefix=_menu_prefix,
    )
    activity = _verify_storage_and_computer(
        observed, report, require, opts,
        storage=storage, package=package, scratch_inspect=scratch_inspect,
        sd_transfer_clock=sd_transfer_clock, configuration_storage=configuration_storage,
        fpga_identity=fpga_identity, computer=computer, computer_activity=computer_activity,
    )
    return _finalize_boot_report(
        report, observed, stages, loader_stages, tail, opts, activity,
        sd_transfer_clock=sd_transfer_clock, hps_io=hps_io, computer_activity=computer_activity,
    )
