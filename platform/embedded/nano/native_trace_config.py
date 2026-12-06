"""Configuration, computer reload, and reader trace decoders for Nano probes."""

import importlib
import importlib.util
from pathlib import Path
import re
import sys

_HERE = Path(__file__).resolve().parent


def _import_rules():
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
_boot = _load_sibling('native_trace_boot')

_config_trace = _load_sibling('configuration_trace')
extract_configuration = _config_trace.extract
FIXED_PROGRAM_TICKS = _config_trace.FIXED_PROGRAM_TICKS
_reader_trace = _load_sibling('reader_trace')
extract_reader_trace = _reader_trace.extract
validate_reader_trace = _reader_trace.validate
decode_menu_trace = _load_sibling('menu_trace').decode
decode_native_boot = _boot.decode_native_boot

H = _rules.H
MAX_BYTES = _rules.MAX_BYTES
RULES = _rules.RULES
_ComputerContinuation = _rules._ComputerContinuation


def decode_native_configuration(data, build_id, owner_seed, *, fpga_identity, configuration, from_storage=False, reader_memory=None, ddr_read=None, computer=None, computer_activity=False, cpu_mapping=None, atf=None,
                                computer_reload=False, computer_storage_return=False, menu_read=None, retained_reader_route=None, _continuation=None, _require_activation=False, _menu_prefix=False):
    """Observe a contained transfer followed by the selected reclosed probe.

    The maps come from independently checked build receipts. Variable-length
    WRITE/completion polling is checked here, while the existing decoder still
    checks every SPL, CPU, ownership, readiness and identity observation. The
    explicit computer mode requires its command-cycle report and owned master
    stop. The separately selected activity mode also checks actual fetch-bus
    progress and held stability. Neither grants ordinary runtime admission.
    """
    if type(computer_reload) is not bool:
        raise ValueError('computer reload must come from the checked build selection')
    if type(computer_storage_return) is not bool or computer_storage_return and not computer_reload:
        raise ValueError('computer storage return requires the selected two-load diagnostic')
    if retained_reader_route is not None and menu_read is None:
        raise ValueError('retained reader route requires its explicit MENU selection')
    if menu_read is not None:
        if (type(computer_activity) is not bool or from_storage is not True or reader_memory is None or cpu_mapping is None or ddr_read is not None or computer is not None or computer_activity or
                computer_reload or computer_storage_return or _continuation is not None or _require_activation or _menu_prefix):
            raise ValueError('menu presentation requires its separate complete stored configuration path')
        return decode_menu_trace(
            data, identity=fpga_identity, memory=reader_memory, contract=menu_read, rules=dict(RULES),
            retained_reader_route=retained_reader_route,
            base_decode=lambda prefix: decode_native_configuration(
                prefix, build_id, owner_seed, fpga_identity=fpga_identity,
                configuration=configuration, from_storage=True, reader_memory=reader_memory,
                cpu_mapping=cpu_mapping, atf=atf, _menu_prefix=True))
    if computer_reload:
        if (from_storage is not True or reader_memory is None or computer is None or not computer_activity or
                ddr_read is not None or _continuation is not None or _require_activation):
            raise ValueError('two-load diagnostic requires the selected stored held-data computer path')
        return decode_native_computer_reload(
            data, build_id, owner_seed, fpga_identity=fpga_identity,
            configuration=configuration, reader_memory=reader_memory, computer=computer,
            cpu_mapping=cpu_mapping, computer_storage_return=computer_storage_return, atf=atf)
    if ddr_read is not None:
        if from_storage is not True or reader_memory is None or computer is not None or computer_activity:
            raise ValueError('active DDR read requires the exact stored configuration and pinned memory')
        decode = _load_sibling('ddr_trace').decode
        return decode(
            data, build_id, owner_seed, identity=fpga_identity, memory=reader_memory, contract=ddr_read, rules=dict(RULES),
            base_decode=lambda prefix: decode_native_configuration(
                prefix, build_id, owner_seed, fpga_identity=fpga_identity,
                configuration=configuration, from_storage=from_storage, reader_memory=reader_memory,
                cpu_mapping=cpu_mapping, atf=atf))
    if type(from_storage) is not bool:
        raise ValueError('configuration source must be selected by the checked build profile')
    if _continuation is not None and type(_continuation) is not _ComputerContinuation:
        raise ValueError('checked computer continuation required')
    if type(_require_activation) is not bool or _require_activation and (computer is None or reader_memory is None or not from_storage or not computer_activity):
        raise ValueError('fresh activation requires the selected stored computer reload')
    generation = _continuation.generation if _continuation is not None else 4 if from_storage else 1
    fields = {
        'format', 'scope', 'package_id', 'build_id', 'core_sha256', 'core_sha384', 'core_size',
        'base', 'size', 'dram_base', 'chunk_bytes', 'chunk_sha384',
    }

    def digest(value, length):
        return isinstance(value, str) and re.fullmatch('[0-9a-f]{' + str(length) + '}', value) is not None

    if (not isinstance(configuration, dict) or set(configuration) != fields or not isinstance(fpga_identity, dict) or
            configuration['format'] != 1 or type(configuration['format']) is not int or
            configuration['scope'] != 'sealed-cold-configuration-v1' or
            any(type(configuration[k]) is not int for k in ('core_size', 'base', 'size', 'dram_base', 'chunk_bytes')) or
            not 0 < configuration['core_size'] <= 8 << 20 or configuration['core_size'] & 3 or
            configuration['base'] != 0x94800000 or configuration['size'] != 8 << 20 or configuration['dram_base'] != 0x80000000 or
            not 0 < configuration['chunk_bytes'] <= 0xffff0 or configuration['chunk_bytes'] & 63 or
            configuration['package_id'] != fpga_identity.get('package_id') or
            configuration['build_id'] != fpga_identity.get('build_id') or not digest(configuration['core_sha256'], 64) or
            not digest(configuration['core_sha384'], 96) or not isinstance(configuration['chunk_sha384'], list) or
            len(configuration['chunk_sha384']) != (configuration['core_size'] + configuration['chunk_bytes'] - 1) // configuration['chunk_bytes'] or
            not all(digest(value, 96) for value in configuration['chunk_sha384'])):
        raise ValueError('independently checked sealed configuration map required')
    if not isinstance(data, (str, bytes, bytearray, memoryview)):
        raise TypeError('serial bytes or text required')
    raw = data.encode() if isinstance(data, str) else bytes(data)
    if len(raw) > MAX_BYTES:
        return decode_native_boot(
            raw, build_id, owner_seed, fpga_identity=fpga_identity, fpga_configuration=True,
            configuration_storage=from_storage, reader_memory=reader_memory, computer=computer,
            computer_activity=computer_activity, cpu_mapping=cpu_mapping, atf=atf,
            _continuation=_continuation, _menu_prefix=_menu_prefix)
    parsed = extract_configuration(
        raw, configuration, generation=generation,
        previous=_continuation.previous if _continuation is not None else 0,
        rearm=_continuation is not None, require_activation=_require_activation)
    parts, extra, errors = parsed['parts'], parsed['records'], parsed['errors']
    complete, programmed_row, activation_row = parsed['complete'], parsed['programmed'], parsed['activation']
    owner, offset = parsed['owner'], parsed['offset']

    def require(condition, reason):
        if not condition:
            errors.append(reason)

    report = decode_native_boot(
        b'\n'.join(parts), build_id, owner_seed, fpga_identity=fpga_identity, fpga_configuration=True,
        configuration_storage=from_storage, reader_memory=reader_memory, computer=computer,
        computer_activity=computer_activity, cpu_mapping=cpu_mapping, atf=atf,
        _continuation=_continuation, _menu_prefix=_menu_prefix)
    observed = {row['stage']: row for row in report['records']}
    source = observed.get('hps_context')
    query = observed.get('fpga_query')
    if extra:
        require(source is not None and source['line'] < extra[0]['line'] and source['values']['owner'] == owner,
                'configuration preceded or changed the closed HPS source')
    if query:
        require(programmed_row is not None and programmed_row['line'] < query['line'] and all(row['line'] < query['line'] for row in extra),
                'FPGA identity/readiness preceded contained configuration completion')
    if report['complete']:
        require(complete and programmed_row is not None, 'native identity is missing contained configuration proof')
    report['errors'].extend(errors)
    report['complete'] = report['complete'] and complete and programmed_row is not None and not report['errors']
    if computer_activity:
        report['computer_activity']['complete'] = report['complete']
        if 'computer_control_observation' in report:
            report['computer_control_observation']['execution_observed'] = report['complete']
    report['records'] = sorted(report['records'] + extra, key=lambda row: row['line'])
    report['last_checkpoint'] = report['records'][-1]['stage'] if report['records'] else None
    report['configuration_transfer'] = {
        'complete': complete and programmed_row is not None and not errors,
        'completed_bytes': offset, 'core_sha256': configuration['core_sha256'],
        'arena_base': configuration['base'], 'arena_size': configuration['size'],
    }
    if activation_row is not None:
        report['fabric_activation'] = activation_row['values']
    if parsed['timing'] is not None:
        report['configuration_timing'] = parsed['timing']
    return report


def decode_native_computer_reload(data, build_id, owner_seed, *, fpga_identity, configuration, reader_memory, computer, cpu_mapping=None, computer_storage_return=False, atf=None):
    """Check one cold boot and two framed fixed-package computer load/returns.

    The second phase inherits only the first verified return's owner and exact
    generation. It must provide new transfer, activation, readiness, master-stop
    and fetch evidence; it cannot substitute an earlier boot or receipt.
    """
    if type(computer_storage_return) is not bool or computer_storage_return and cpu_mapping is None:
        raise ValueError('storage return requires its explicit build selection and CPU mapping contract')
    if not isinstance(data, (str, bytes, bytearray, memoryview)):
        raise TypeError('serial bytes or text required')
    raw = data.encode() if isinstance(data, str) else bytes(data)
    report = {
        'complete': False, 'loader_ready': False, 'records': [], 'errors': [],
        'last_checkpoint': None, 'core_load_acceptance': False, 'execution_observed': False, 'cycles': [],
    }
    if len(raw) > MAX_BYTES:
        report['errors'].append('capture exceeds byte bound')
        return report
    parts = raw.split(b'\n')
    active = None
    frames = []
    storage = []
    storage_rules = (
        ('begin', re.compile(rf'FES_NATIVE_STORAGE_RETURN BEGIN owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) package_id=(?P<package_id>[0-9a-f]{{64}}) data_held=1')),
        ('active', re.compile(rf'FES_NATIVE_STORAGE_RETURN ACTIVE owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) return_generation=(?P<return_generation>[0-9]{{1,20}}) writes=disabled')),
        ('contained', re.compile(rf'FES_NATIVE_STORAGE_RETURN CONTAINED owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}}) return_generation=(?P<return_generation>[0-9]{{1,20}}) package_id=(?P<package_id>[0-9a-f]{{64}}) source=sd writes=disabled')),
    )
    begin = re.compile(rf'FES_NATIVE_FPGA_CYCLE BEGIN cycle=(?P<cycle>[12]) count=2 owner=(?P<owner>{H}) generation=(?P<generation>[0-9]{{1,20}})')
    end = re.compile(r'FES_NATIVE_FPGA_CYCLE END cycle=(?P<cycle>[12]) count=2')
    options = dict(
        fpga_identity=fpga_identity, configuration=configuration, from_storage=True,
        reader_memory=reader_memory, computer=computer, computer_activity=True,
        cpu_mapping=cpu_mapping, atf=atf, _require_activation=True,
    )

    def require(condition, reason):
        if not condition:
            report['errors'].append(reason)

    def phase(frame, stop, ended):
        continued = None
        if frames:
            first = frames[0]['report']
            closed = first.get('computer_control_observation')
            if not frames[0]['verified'] or closed is None:
                require(False, 'second reload lacks a fully verified preceding return')
                return None
            previous = first['fabric_activation']['generation']
            generation = closed['generation']
            if computer_storage_return:
                if len(storage) != 3 or report['errors']:
                    require(False, 'second reload lacks its complete owned SD return/reselection')
                    return None
                generation = storage[-1]['values']['generation']
            continued = _ComputerContinuation(closed['owner'], generation, previous, computer_storage_return)
        wanted_generation = continued.generation if continued is not None else 4
        require(frame['cycle'] == len(frames) + 1 and frame['generation'] == wanted_generation,
                'reload marker changed cycle or returned generation')
        if continued is not None:
            require(frame['owner'] == continued.owner, 'reload changed the preceding return owner')
        selected = [b''] * (stop + 1)
        for index in range(0 if not frames else frame['begin'] + 1, stop):
            if index != frame['begin']:
                selected[index] = parts[index]
        decoded = decode_native_configuration(b'\n'.join(selected), build_id, owner_seed, **options, _continuation=continued)
        context = next((row['values'] for row in decoded['records'] if row['stage'] == 'hps_context'), None)
        if context is not None:
            require(context['owner'] == frame['owner'] and context['generation'] == frame['generation'],
                    'reload marker differs from its fresh HPS context')
        if ended:
            require(decoded['complete'], 'ended reload cycle lacks complete transfer and return evidence')
            timing = decoded.get('configuration_timing')
            require(timing is not None and 0 < timing['interval_ticks'] < FIXED_PROGRAM_TICKS,
                    'reload lacks bounded configuration timing')
            samples = decoded.get('computer_activity', {}).get('samples', [])
            require(bool(samples) and samples[0]['fetches'] == 0 and samples[0]['address'] == 0,
                    'newly configured computer did not start with a fresh fetch counter/address')
        report['errors'].extend('cycle ' + str(frame['cycle']) + ': ' + error for error in decoded['errors'])
        return {
            'cycle': frame['cycle'], 'begin_line': frame['begin'] + 1, 'end_line': stop + 1 if ended else None,
            'ended': ended, 'verified': ended and decoded['complete'] and not report['errors'], 'report': decoded,
        }

    forbidden_before = (
        'FES_NANO_CORE_', 'FES_NANO_FABRIC_ACTIVATION', 'FES_NATIVE_HPS_CONTEXT',
        'FES_NATIVE_FPGA_PROGRAMMED', 'FES_NATIVE_COMPUTER_',
    )
    for index, fragment in enumerate(parts[:-1]):
        line = fragment.decode(errors='replace').rstrip('\r')
        if ('FES_' in line and re.search(r'\b(?:REJECT|FAIL|EXCEPTION)\b', line)) or line.startswith(('panic:', 'fatal error:')):
            require(False, 'failure marker at line ' + str(index + 1))
        match = begin.fullmatch(line)
        if match:
            require(active is None and len(frames) < 2, 'reload opening repeated or overlapped')
            if active is None and len(frames) < 2:
                active = {key: int(value, 16 if key == 'owner' else 10) for key, value in match.groupdict().items()}
                active['begin'] = index
            continue
        match = end.fullmatch(line)
        if match:
            require(active is not None and int(match['cycle']) == active['cycle'], 'reload ending lacks its matching opening')
            if active is not None:
                decoded = phase(active, index, True)
                if decoded is not None:
                    frames.append(decoded)
                active = None
            continue
        if line.startswith('FES_NATIVE_FPGA_CYCLE'):
            require(False, 'malformed reload marker at line ' + str(index + 1))
            continue
        if line.startswith('FES_NATIVE_STORAGE_RETURN'):
            require(computer_storage_return, 'unexpected storage-return observation')
            eligible = active is None and len(frames) == 1 and frames[0]['verified']
            require(eligible, 'storage return is outside its verified first-core return')
            matched = False
            for position, (kind, pattern) in enumerate(storage_rules):
                found = pattern.fullmatch(line)
                if found is None:
                    continue
                matched = True
                require(len(storage) == position, 'storage return observation repeated or reordered')
                values = {key: value if key == 'package_id' else int(value, 16 if key == 'owner' else 10)
                          for key, value in found.groupdict().items()}
                if eligible:
                    closed = frames[0]['report']['computer_control_observation']
                    require(values['owner'] == closed['owner'] and closed['generation'] <= (1 << 64) - 4,
                            'storage return changed its core-return owner or exhausted generations')
                    delta = (0, 2, 3)[position]
                    require(values['generation'] == closed['generation'] + delta and
                            values.get('return_generation', closed['generation']) == closed['generation'],
                            'storage lease is not the exact returned/query/prepare/contain sequence')
                    require(values.get('package_id', configuration['package_id']) == configuration['package_id'],
                            'storage reselection changed the compiled package')
                if len(storage) == position and len(storage) < 3:
                    storage.append({'stage': 'storage_return_' + kind, 'line': index + 1, 'values': values})
                break
            require(matched, 'malformed storage-return observation at line ' + str(index + 1))
            continue
        if active is None:
            critical = line.removeprefix('NOTICE:').lstrip()
            if frames:
                require(not critical.startswith(('FES_', 'U-Boot ', 'Trying to boot from ', 'SOCFPGA_')),
                        'unframed boot/device observation at line ' + str(index + 1))
            else:
                require(not critical.startswith(forbidden_before), 'configuration appeared before its reload opening')
    report['cycles'] = frames[:]
    if active is not None:
        partial = phase(active, len(parts) - 1, False)
        if partial is not None:
            report['cycles'].append(partial)
    elif not frames:
        # Preserve bounded loader progress while SD retention precedes BEGIN.
        prefix = decode_native_configuration(raw, build_id, owner_seed, **options)
        report['loader_ready'] = prefix['loader_ready']
        report['records'] = prefix['records']
        report['errors'].extend(prefix['errors'])
    if report['cycles']:
        report['loader_ready'] = report['cycles'][0]['report']['loader_ready']
        report['records'] = [row for cycle in report['cycles'] for row in cycle['report']['records']]
    if computer_storage_return:
        report['records'] = sorted(report['records'] + storage, key=lambda row: row['line'])
    if len(frames) == 2:
        a = frames[0]['report'].get('configuration_timing')
        b = frames[1]['report'].get('configuration_timing')
        require(a is not None and b is not None and b['first_counter'] > a['last_counter'] and
                b['hash_ticks'] - b['interval_hash_ticks'] >= a['hash_ticks'], 'reload timing or digest counter regressed across configurations')
    if computer_storage_return:
        report['storage_return_observation'] = {
            'complete': len(storage) == 3 and not report['errors'],
            'records': storage, 'runtime_admission': False,
        }
    report['complete'] = (len(frames) == 2 and active is None and not parts[-1] and not report['errors'] and
                          all(f['report']['complete'] for f in frames) and (not computer_storage_return or len(storage) == 3))
    report['execution_observed'] = report['complete']
    report['last_checkpoint'] = 'reload_complete' if report['complete'] else report['records'][-1]['stage'] if report['records'] else None
    return report


def decode_native_reader_configuration(data, build_id, owner_seed, *, fpga_identity, configuration, from_storage=False, cpu_mapping=None, atf=None):
    """Require the contained transfer, exact reader recipe and reclosed identity."""
    captured = extract_reader_trace(data)
    report = decode_native_configuration(
        captured['stripped'], build_id, owner_seed,
        fpga_identity=fpga_identity, configuration=configuration,
        from_storage=from_storage, cpu_mapping=cpu_mapping, atf=atf)
    rows = {row['stage']: row for row in report['records']}
    source = rows.get('hps_context')
    reader = {'complete': False, 'errors': [], 'records': []}
    if source:
        reader = validate_reader_trace(
            captured['events'], owner=source['values']['owner'],
            source_generation=4 if from_storage else 1,
            abi=fpga_identity['control_abi'], build_id=fpga_identity['build_id'])
    errors = captured['errors'] + reader['errors']

    def require(condition, message):
        if not condition:
            errors.append(message)

    if captured['events']:
        first = captured['events'][0]['line']
        last = captured['events'][-1]['line']
        prior = rows.get('identity_access_30_after')
        closed = rows.get('identity_close')
        require(prior is not None and first > prior['line'], 'reader started before verified idle identity')
        if closed:
            require(last < closed['line'], 'reader continued after control close')
    receipt = captured['receipt']
    identity = rows.get('fpga_identity')
    if receipt:
        require(identity is not None and identity['line'] < receipt['line'], 'reader receipt preceded reclosed identity')
        require(source is not None and receipt['values'] == {
            'owner': source['values']['owner'],
            'generation': (4 if from_storage else 1) + 2,
        }, 'reader receipt changed closed ownership')
        require(reader['complete'], 'native reader receipt lacks complete firmware observations')
    report['errors'].extend(errors)
    report['complete'] = bool(report['complete'] and reader['complete'] and receipt and not report['errors'])
    extra = list(reader['records'])
    if receipt:
        extra.append({'stage': 'fpga_reader', 'line': receipt['line'], 'values': receipt['values']})
    report['records'] = sorted(report['records'] + extra, key=lambda row: row['line'])
    report['last_checkpoint'] = report['records'][-1]['stage'] if report['records'] else None
    report['reader_cycle'] = {key: value for key, value in reader.items() if key not in ('records', 'errors')}
    report['reader_cycle']['complete'] = report['complete']
    return report
