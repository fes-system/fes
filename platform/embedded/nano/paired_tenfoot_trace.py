"""Bounded menu/core board-test controller with injectable transport and lease.

The operator independently admits the current sealed sources and matched boot
artifacts before construction. UART evidence alone grants no memory mapping,
device control, electrical qualification or general appliance acceptance.
"""
import copy
from remap_trace import extract as extract_remap, MARKERS as REMAP_MARKERS
import json
import re
import threading
import time

import hps_context
import tenfoot_trace as app
import installer_trace as installer_view
from menu_service_trace import MenuTrace, PREFIX as MENU
from native_trace import decode_native_boot, RULES
from paired_firmware_trace import configuration, menu_closed, menu_opening
from service_trace import closed, opening, number, require
from shared_input_trace import SharedInput, PREFIX as USB, record as usb_record
from input_action_trace import PREFIX as INPUT_ACTION, record as input_action, validate as validate_actions
from window_trace import reader_route
from sdm_trace.rearm_observation import SourceSequence

BEGIN = b'FES_NATIVE_TENFOOT_BEGIN display=fpga-menu input='
EXIT = re.compile(rb'FES_NATIVE_TENFOOT_EXIT state=parked generation=([0-9]{1,20})')
ARM = re.compile(rb'(?:NOTICE:[ \t]+)?FES_NANO_CORE_TRANSFER phase=arm ')


def menu_policy(record, owner):
    """Pure compiled contract check; does not replace fresh source admission."""
    require(type(record) is dict and record.get('tenfoot_serial') is True,
            'explicit selected Tenfoot build required')
    companion = hps_context.compiled_menu_program(record)
    require(companion is not None, 'complete compiled menu companion required')
    require(record.get('hps_context_sha256') == hps_context.digest(record['hps_context']),
            'computer boot context digest differs')
    hps_context.validate_reader_memory(record['hps_context'], record['hps_reader_memory'])
    for name in ('hps_control', 'hps_configuration', 'hps_reader_memory'):
        require(record.get(name+'_sha256') == hps_context.digest(record[name]),
                'paired original '+name+' digest differs')
    for context, descriptor in ((record['hps_context'], record['hps_configuration']),
                                (companion['context'], companion['configuration'])):
        require(all(descriptor[key] == context[key] for key in
                    ('package_id', 'build_id', 'core_sha256', 'core_size')),
                'paired configuration differs from its role context')
    mapping = hps_context.cpu_mapping(record['hps_control'], record['hps_configuration'],
                                      record['hps_reader_memory'], menu_program=companion)
    require(record.get('cpu_mapping') == mapping and
            record.get('cpu_mapping_sha256') == hps_context.digest(mapping),
            'paired CPU mapping differs from the explicit union reservation')
    context = companion['context']
    identity = {name: context[key] for name, key in
                (('PackageID', 'package_id'), ('CoreID', 'core_id'), ('ABI', 'abi'),
                 ('BuildID', 'build_id'), ('Platform', 'platform'), ('Device', 'device'),
                 ('ProgrammingProfile', 'programming_profile'), ('Major', 'abi_major'),
                 ('Minor', 'abi_minor'), ('ProgrammedSHA256', 'core_sha256'))}
    identity['ActivationReceiptSHA256'] = ''
    contract = dict(identity=identity, owner=owner, source_sha256=record['hps_context_sha256'],
                    **{key+'_sha256': hps_context.digest(companion[key])
                       for key in ('memory', 'control', 'access')})
    return copy.deepcopy(companion), contract


def observations(data, input_mode, *, startup=False, installer=False, generation_origin=0, installing=False,
                 preferences_mode='ram'):
    """Framing only: safe to call repeatedly on a growing transport buffer."""
    require(type(data) is bytes and 0 < len(data) <= app.MAX_BYTES and data.endswith(b'\n'),
            'bounded complete paired App capture required')
    require(type(installer) is type(installing) is bool and number(generation_origin,(1<<64)-1),
            'explicit paired observation context required')
    require(preferences_mode in ('ram', 'sd-checkpoint'), 'explicit preferences mode required')
    rows = []
    begin = BEGIN+input_mode.encode()+b' preferences='+preferences_mode.encode()
    for index, line in enumerate(data.splitlines(keepends=True), 1):
        raw = line.rstrip(b'\r\n')
        if raw.startswith(app.PREFIX):
            states, evidence, exited = app.packet(line, generation_origin=generation_origin, installing=installing)
            require(len(states) == 1 and not evidence and exited is None, 'invalid paired App state')
            kind, value = 'app', states[0]
        elif raw.startswith(MENU):
            # Stateful MenuTrace verification happens exactly once, after the
            # exchange completes. Do not change it in a polling predicate.
            kind, value = 'menu', line
        elif raw.startswith(app.FETCH):
            require(not installing, 'core fetch during paired installation')
            kind, value = 'fetch', app.fetch_observation(raw[len(app.FETCH):], generation_origin=generation_origin)
        elif raw.startswith(installer_view.PREFIX):
            require(installer, 'installer navigation outside selected observer mode')
            kind, value = 'installer', installer_view.record(line)
        elif raw.startswith(USB):
            require(input_mode != 'uart', 'shared USB evidence in UART-only paired App')
            kind, value = 'usb', usb_record(raw, index)
        elif raw.startswith(INPUT_ACTION):
            require(not startup, 'uncommanded lifecycle input during paired startup')
            kind, value = 'input_action', input_action(raw, index, input_mode)
        elif raw == begin:
            require(startup, 'paired App restarted during a key exchange')
            kind, value = 'begin', None
        elif EXIT.fullmatch(raw):
            require(not startup, 'paired App exited during startup')
            kind, value = 'exit', int(EXIT.fullmatch(raw)[1])
            require(value < 1 << 64, 'paired exit generation overflow')
        else:
            text = raw.decode('utf-8')
            require(not text.startswith(('panic:', 'fatal error:')) and
                    not re.search(r'\b(?:FAIL|FAILURE|REJECT|EXCEPTION)\b', text),
                    'native failure in paired App capture')
            require(not any(marker in raw for marker in
                (b'FES_NATIVE_TENFOOT', b'FES_NATIVE_MENU', b'FES_NATIVE_CORE_',
                 b'FES_NATIVE_SHARED_USB', INPUT_ACTION, b'FES_NATIVE_PROGRAM_REPLY', b'FES_NATIVE_WINDOW_REPLY')),
                'foreign or malformed paired App observation')
            kind, value = 'firmware', line
        rows.append(dict(kind=kind, value=value, line=index))
    require(rows[-1]['kind'] in (('app','menu','exit','installer') if installer else ('app','menu','exit')), 'unterminated paired App evidence')
    return rows


def ready_frame(rows, *, generation=None, title=None, titles=None):
    """Frame after Ready: ProgramMenuPlatform presents inner state first.

    This is a repeatable framing predicate, not a committed MenuTrace receipt.
    The caller must subsequently validate the complete ordered observations.
    """
    if not rows or rows[-1]['kind'] != 'menu':
        return False
    states = [row for row in rows if row['kind'] == 'app']
    if not states:
        return False
    state = states[-1]
    view = state['value']
    value = json.loads(rows[-1]['value'][len(MENU):])
    return (type(value) is dict and value.get('event') == 'frame' and
            rows[-1]['line'] > state['line'] and view['native']['State'] == 'ready' and
            view['session'] == 'idle' and not view['loading'] and
            (len(view['titles']) == 2 if titles is None else sorted(view['titles']) == sorted(titles)) and
            (generation is None or view['native']['Generation'] == generation) and
            (title is None or view['titles'][view['focus']] == title))


def split_arm(data, *, source_rearm=False):
    lines = data.splitlines(keepends=True)
    positions = [i for i, line in enumerate(lines) if ARM.match(line)]
    require(len(positions) == 1, 'exactly one paired configuration start required')
    index = positions[0]
    if source_rearm:
        releases = [i for i, line in enumerate(lines) if b'FES_NANO_SOURCE_RELEASE ' in line]
        require(len(releases) == 1 and releases[0] < index, 'next source has no preceding owned release')
        index = releases[0]
    return b''.join(lines[:index]), b''.join(lines[index:])


class PairedTenfootClient(app.TenfootClient):
    """Explicit paired lifecycle; core-only TenfootClient remains unchanged."""
    def __init__(self, initial, *, build_record, build_id, owner_seed, atf, package,
                 programs, exchange, owns, now=time.monotonic, record=lambda _: None,
                 shared_usb=None, firmware_ram_trace=False, firmware_mmu=None,
                 installer=False, initial_titles=None, boot_startup=None, capability_observe=False,
                 remap_observe=False, retained_reader_route=None, source_rearm_profile=None):
        require(all(callable(f) for f in (exchange, owns, now, record)), 'owned exchange hooks required')
        require(type(installer) is bool, 'explicit paired observer mode required')
        require(type(programs) is list and (1 <= len(programs) <= 32 if installer else len(programs) == 2),
                'bounded explicit activation choices required')
        count = len(programs)
        require(len({p['title'] for p in programs}) == count and
                len({(p['identity']['PackageID'], p['identity']['ActivationReceiptSHA256'])
                     for p in programs}) == count, 'explicit distinct titled activation choices required')
        require(type(initial_titles) is list and len(initial_titles) <= 32 and all(
                    type(title) is str and 0 < len(title) <= 256 for title in initial_titles)
                if installer else initial_titles is None,
                'explicit bounded initial installer catalogue required')
        require(type(capability_observe) is type(remap_observe) is bool and
                (not remap_observe or capability_observe),
                'explicit remap/capability diagnostic selection required')
        self.retained_reader_route = None
        if retained_reader_route is not None:
            require(build_record.get('configuration_retained') is True and
                    build_record.get('sdm_reader_route') == retained_reader_route,
                    'retained reader requires its explicitly selected build')
            self.retained_reader_route = copy.deepcopy(reader_route.checked(build_record))
        _, self.remap_observation = extract_remap(initial,required=remap_observe)
        require((self.remap_observation is not None) == remap_observe,
                'unexpected remap diagnostic outside selected boot')
        self.installer = installer
        self.generation_origin = 0
        self.catalogue_titles = list(initial_titles) if installer else [p['title'] for p in programs]
        self.navigation = None
        require(all('fetch_address' not in p or number(p['fetch_address'], 65535)
                    for p in programs), 'explicit fetch address must be a 16-bit integer')
        self.programs = copy.deepcopy(programs)
        for p in self.programs:
            app.program_tape(p)
            app.program_disk(p)
        self.usb = SharedInput(shared_usb) if shared_usb is not None else None
        self.input_mode = 'uart' if self.usb is None else self.usb.input_mode
        writable = build_record.get('writable_storage_plan')
        require(writable is None or type(writable) is dict, 'compiled writable storage selection differs')
        self.preferences_mode = 'ram' if writable is None else 'sd-checkpoint'
        rows = self._observations(initial, startup=True)
        # Decode only the actual boot prefix. The first menu transfer follows
        # FAT mount, before BEGIN; it is runtime evidence, not boot evidence.
        first_arm = next((i for i, r in enumerate(rows) if r['kind'] == 'firmware'
                          and ARM.match(r['value'])), None)
        require(first_arm is not None, 'initial paired menu configuration absent')
        prefix = rows[:first_arm]
        require(all(r['kind'] in ('firmware', 'usb') for r in prefix), 'App/menu preceded native boot')
        boot_data = b''.join(r['value'] for r in prefix if r['kind'] == 'firmware')
        options = dict(firmware_ram_trace=firmware_ram_trace,capability_observe=capability_observe)
        if boot_startup is not None:options['boot_startup']=boot_startup
        if firmware_mmu is not None:options['firmware_mmu']=firmware_mmu
        if self.usb is not None:
            options.update(usb_control=True, usb_shared=True,
                           hps_context=self.usb.policy['hps_context'], hps_io=self.usb.policy['hps_io'])
        boot = decode_native_boot(boot_data, build_id, owner_seed, package=package, atf=atf, **options)
        require(not boot['errors'] and boot['loader_ready'] and
                boot['last_checkpoint'] == ('el1' if self.usb is None else 'hps_io_pass'),
                'matched paired App boot rejected')
        self.owner = next(r['values']['owner'] for r in boot['records'] if r['stage'] == 'spl_handoff')
        self.companion, contract = menu_policy(build_record, self.owner)
        require(type(build_record.get('usb_shared', False)) is bool and
                type(build_record.get('usb_control', False)) is bool and
                (shared_usb is not None) == build_record.get('usb_shared', False) ==
                build_record.get('usb_control', False) and
                build_record.get('usb_input') == (None if self.usb is None else self.usb.policy['input']),
                'paired shared input selection differs from its build')
        context = build_record['hps_context']
        require(package == dict(package_id=context['package_id'], build_id=context['build_id'],
                                payload_sha256=context['core_sha256'], payload_bytes=context['core_size']),
                'matched boot package differs from the original computer anchor')
        verify_arena = build_record.get('verify_menu_arena', False)
        require(type(verify_arena) is bool, 'compiled menu arena verification selection differs')
        self.menu = MenuTrace(contract, sampled=not verify_arena)
        if self.usb is not None:
            require(self.usb.policy['hps_context'] == dict(
                sha256=build_record['hps_context_sha256'],
                package_id=build_record['hps_context']['package_id'],
                build_id=build_record['hps_context']['build_id']), 'shared USB uses another boot anchor')
            usb_rows = [r['value'] for r in prefix if r['kind'] == 'usb']
            ready_at = next((i for i, row in enumerate(prefix) if row['kind'] == 'usb'), 0)
            require(len(usb_rows) == 1 and ready_at > 0 and
                    prefix[ready_at-1]['kind'] == 'firmware' and
                    prefix[ready_at-1]['value'].rstrip().startswith(b'FES_NATIVE_HPS_IO PASS '),
                    'shared Ready must immediately follow sealed pin proof')
            self.usb.startup(usb_rows, self.owner, boot)
        else:
            require(not any(r['kind'] == 'usb' for r in prefix), 'unexpected shared startup')
        self.startup_cpu = app.startup_checkpoints(boot_data)
        self.boot = boot
        self.source_sequence = None
        if source_rearm_profile is not None:
            require(capability_observe and remap_observe and self.retained_reader_route is not None,
                    'source rearm requires explicit capability, initial remap and retained reader observations')
            self.source_sequence = SourceSequence(source_rearm_profile, build_record,
                                                  self.retained_reader_route, boot)
        self.exchange, self.owns, self.now, self.record = exchange, owns, now, record
        self.active = threading.Lock()
        self.retired = False
        self.loads = 0
        self.previous_configuration = 0
        self.last_counter = 0
        self.bridge_generation = 1  # trusted cold owner; SD reaches source4
        self.menu_source = None
        self.core_source = None
        self.records = []
        self.view = None
        require(self.owns(), 'paired App console claim absent')
        self.startup = self._consume(rows[first_arm:], 'startup', 0, None)
        require(self.view is not None and self._ready(self.view), 'paired App is not initially Ready')

    def _observations(self, data, *, startup=False):
        if not startup:
            require(not any(marker in data for marker in REMAP_MARKERS),
                    'remap diagnostic repeated after initial configuration')
        return observations(data, self.input_mode, startup=startup, installer=self.installer,
                            generation_origin=self.generation_origin, preferences_mode=self.preferences_mode)

    def _ready(self, value):
        return (value['native']['State'] == 'ready' and value['session'] == 'idle' and
                not value['loading'] and (sorted(value['titles']) == sorted(self.catalogue_titles) if self.installer else len(value['titles']) == 2))

    def _state(self, value, generation, allowed, identity=None, *, catalogue_titles=None):
        n = value['native']
        require(n['Owner'] == self.owner and n['Generation'] == generation and n['State'] in allowed,
                'App ownership/generation/state changed')
        expected_titles = self.catalogue_titles if catalogue_titles is None else catalogue_titles
        require(not value['titles'] or sorted(value['titles']) == sorted(expected_titles), 'App catalogue changed')
        selected = n['State'] in ('running','returning') or n['State'] == 'loading' and (generation-self.generation_origin)%2 == 1
        if identity is not None and selected:
            require(n['Identity'] == identity, 'App published wrong retained identity')
        if n['State'] in ('running','returning'):
            program = next((p for p in self.programs if p['identity'] == n['Identity']), None)
            require(program is not None, 'App tape has no selected program')
            actual = None if 'tape_sha256' not in n else dict(sha256=n['tape_sha256'],bytes=n['tape_bytes'])
            require(actual == app.program_tape(program), 'App published wrong retained tape')
            disk = None if 'disk_sha256' not in n else dict(sha256=n['disk_sha256'],bytes=n['disk_bytes'])
            require(disk == app.program_disk(program), 'App published wrong retained D64')

    def _configured(self, result):
        timing = result['configuration_timing']
        require(timing['first_counter'] > self.last_counter, 'paired configuration counter restarted')
        self.last_counter = timing['last_counter']
        self.previous_configuration = result['configuration_generation']

    def _consume(self, rows, op, generation, selected, input_source='uart'):
        initial_smmu=self.boot.get('capability_boot_smmu')
        if initial_smmu is not None:
            smmu_pattern=dict(RULES)['smmu']
            for row in rows:
                if row['kind']!='firmware':continue
                value=row['value'].decode('utf-8').rstrip('\r\n')
                require('FES_NANO_CAPABILITY' not in value,'capability observation repeated after boot')
                match=smmu_pattern.fullmatch(value)
                if match is not None:
                    require(all(int(match[key],16)==initial_smmu[key] for key in ('idr0','idr1','aidr','s_idr1')),
                            'paired SMMU identity changed after boot')
        firmware = b''
        states, menus, usb_rows, fetches = [], [], [], []
        input_actions = []
        begins = 0
        exited = None
        rank = -1
        previous_generation = generation
        terminal = False
        returned_core = False
        opened_menu = 0
        returned_menu = 0
        first_mutation = None
        last_firmware = None
        resume_boundary = None
        final_menu_return = None
        final_menu_mutation = None
        ready_line = None
        ready_presented = False
        navigation = []
        for row in rows:
            kind, value, line = row['kind'], row['value'], row['line']
            require(exited is None, 'evidence followed final paired exit')
            if kind == 'firmware':
                require(not terminal or app.quiet(value), 'firmware followed published terminal App ownership')
                firmware += value
                if not app.quiet(value):
                    if first_mutation is None:
                        first_mutation = line
                    last_firmware = line
                    if op == 'quit' and opened_menu and not returned_menu and final_menu_mutation is None:
                        final_menu_mutation = line
            elif kind == 'begin':
                require(op == 'startup' and begins == 0 and self.menu_source is not None and
                        not states and app.quiet(firmware), 'paired App began before initial menu')
                begins += 1
            elif kind == 'usb':
                require(op != 'startup', 'shared USB restarted after initial boot')
                usb_rows.append(value)
            elif kind == 'input_action':
                if value['action'] in ('select', 'stop'):
                    require(first_mutation is None and not usb_rows,
                            'input action followed firmware mutation or USB pause')
                else:
                    require(op == 'quit' and returned_core and opened_menu == 1 and
                            self.menu_source is not None and returned_menu == 0,
                            'Quit input preceded verified menu restoration or followed its close')
                input_actions.append(value)
            elif kind == 'installer':
                previous = states[-1] if states else self.view
                require(self.installer and previous is not None and installer_view.matches_state(value, previous),
                        'installer view has no matching cached App ownership')
                navigation.append(value)
                self.navigation = copy.deepcopy(value)
            elif kind == 'menu':
                require(op != 'startup' or begins == 0 or self.menu_source is not None,
                        'initial menu opened after App began')
                observed = self.menu.feed(value)
                if observed['event'] == 'frame':
                    require(op in ('startup', 'focus', 'stop', 'quit') or
                            op == 'launch' and self.menu_source is not None and not returned_menu,
                            'menu frame outside its owned Ready interval')
                    if self.menu_source is None:
                        require(not terminal and op in ('startup', 'stop', 'quit') and not opened_menu,
                                'unexpected independent menu reload')
                        if op != 'startup':
                            core_close, firmware = split_arm(firmware, source_rearm=self.source_sequence is not None)
                            require(self.core_source is not None, 'menu restored without a running core')
                            closed(core_close, self.owner, self.core_source)
                            self.bridge_generation = self.core_source+2
                            self.core_source = None
                            returned_core = True
                        source = self.bridge_generation+3
                        require(observed['source_generation'] == source, 'menu skipped owned core/SD return')
                        source_proof = None
                        if self.source_sequence is not None:
                            firmware, source_proof = self.source_sequence.observe(firmware,
                                self.companion['configuration'], source, self.previous_configuration, 'menu')
                        result = menu_opening(firmware, self.companion['configuration'], self.owner,
                                              source, self.previous_configuration, self.companion['memory'],
                                              retained_reader=self.retained_reader_route,
                                              retained_source_generation=source if source_proof is not None else None)
                        if source_proof is not None:result['source_transfer'] = source_proof
                        self._configured(result)
                        self.menu_source = source
                        self.bridge_generation = source+2
                        firmware = b''
                        opened_menu += 1
                        if op in ('stop', 'quit'):
                            resume_boundary = line
                    else:
                        require(app.quiet(firmware) and observed['source_generation'] == self.menu_source,
                                'menu frame performed unowned firmware work')
                    if op in ('startup', 'focus', 'stop') and ready_line is not None and line > ready_line:
                        ready_presented = True
                else:
                    require(op == 'launch' or op == 'quit' and returned_core and opened_menu == 1,
                            'menu returned outside launch or final park')
                    require(self.menu_source is not None and not terminal and
                            observed['source_generation'] == self.menu_source,
                            'menu return lost its open scope')
                    menu_closed(firmware, self.owner, self.menu_source)
                    self.bridge_generation = self.menu_source+3
                    self.menu_source = None
                    firmware = b''
                    returned_menu += 1
                    final_menu_return = line
                    if first_mutation is None:
                        first_mutation = line
                menus.append(observed)
            elif kind == 'fetch':
                require(op == 'launch' and returned_menu == 1 and self.menu_source is None and
                        not fetches and not terminal, 'fetch outside the selected core launch')
                require(value['owner'] == self.owner and value['generation'] == generation+1 and
                        value['package_id'] == selected['identity']['PackageID'] and
                        value['build_id'] == selected['identity']['BuildID'], 'fetch belongs to another activation')
                require(value.get('tape_bytes',0)==selected.get('tape',{}).get('bytes',0),'fetch tape timing belongs to another media selection')
                app.match_fetch_disk(value, selected)
                if 'fetch_address' in selected:
                    require(value['running']['Address'] == selected['fetch_address'], 'selected fetch address differs')
                source = self.bridge_generation+3
                source_proof = None
                if self.source_sequence is not None:
                    firmware, source_proof = self.source_sequence.observe(firmware,
                        selected['configuration'], source, self.previous_configuration, 'computer')
                result = opening(firmware, selected['configuration'], self.owner, source, self.previous_configuration,
                                 retained_source=self.source_sequence is not None)
                if source_proof is not None:result['source_transfer'] = source_proof
                # Check the same full queue observations as a menu load.
                configuration(firmware, selected['configuration'], self.owner, source, self.previous_configuration)
                self._configured(result)
                self.core_source = source
                self.bridge_generation = source+1
                self.loads += 1
                firmware = b''
                fetches.append(value)
                # Launch drains USB through the verified firmware opening.
                # The frontend may print its read-only fetch diagnostic after
                # Resume; that observation does not extend the paused interval.
                resume_boundary = last_firmware
            elif kind == 'app':
                n = value['native']
                phases = ({'ready': 0} if op in ('startup', 'focus') else
                          {'ready': 0, 'loading': 1, 'running': 2} if op == 'launch' else
                          {'running': 0, 'returning': 1, 'ready': 2})
                require(n['State'] in phases and phases[n['State']] >= rank, 'paired App state regressed')
                rank = phases[n['State']]
                require(n['Generation'] >= previous_generation, 'paired App generation regressed')
                previous_generation = n['Generation']
                expected = generation if op in ('startup', 'focus') or n['State'] in (
                    ('ready', 'loading') if op == 'launch' else ('running', 'returning')) else generation+1
                if op == 'launch' and n['State'] == 'loading' and (n['Generation']-self.generation_origin) % 2 == 1:
                    expected = generation+1
                self._state(value, expected, tuple(phases),
                            selected['identity'] if op == 'launch' else self.view['native']['Identity']
                            if op in ('stop', 'quit') else None)
                if op == 'startup':
                    require(begins == 1 and self.menu_source is not None, 'Ready preceded paired menu/startup')
                if n['State'] == 'running' and op == 'launch':
                    require(len(fetches) == 1 and self.core_source is not None and app.quiet(firmware),
                            'App published Running before verified core opening/fetch')
                if n['State'] == 'ready' and op in ('stop', 'quit'):
                    require(returned_core and opened_menu == 1 and self.menu_source is not None and
                            app.quiet(firmware), 'App published Ready before verified core close/menu restore')
                terminal = (op == 'launch' and n['State'] == 'running' and value['session'] == 'active' or
                            op in ('startup', 'focus', 'stop') and self._ready(value))
                if op in ('startup', 'focus', 'stop') and self._ready(value):
                    if op != 'focus' or value['titles'][value['focus']] == selected['title']:
                        ready_line = line
                        ready_presented = False
                states.append(value)
            elif kind == 'exit':
                require(op == 'quit' and value == generation+2 and returned_core and
                        opened_menu == returned_menu == 1 and self.menu_source is self.core_source is None and
                        app.quiet(firmware), 'final Parked exit omitted core return/menu drain')
                exited = value
        require(app.quiet(firmware), 'unconsumed paired firmware evidence')
        validate_actions(input_actions, op, self.owner, generation, expected_source=input_source)
        require(begins == int(op == 'startup'), 'paired startup count differs')
        if op == 'startup':
            require(opened_menu == 1 and states and self._ready(states[-1]) and ready_presented,
                    'initial App Ready has no subsequent presented launcher frame')
        elif op == 'focus':
            require(ready_presented and not fetches and not usb_rows and not returned_menu and not opened_menu,
                    'focus omitted presentation or changed device ownership')
        elif op == 'launch':
            require(len(fetches) == returned_menu == 1 and states and terminal, 'incomplete paired launch')
        else:
            require(returned_core and opened_menu == 1 and not fetches and
                    (exited is not None if op == 'quit' else states and terminal and ready_presented),
                    'paired return omitted core close or the presented Ready frame')
        result = dict(states=states, menu_observations=menus, fetch_observations=fetches,
                      input_actions=input_actions, exit_generation=exited)
        if self.installer:
            require(navigation or op == 'focus' and self.navigation is not None and
                    installer_view.matches_state(self.navigation,self.view),
                    'selected installer operation omitted navigation observations')
            result['installer_views'] = navigation
        if self.usb is not None and op != 'startup':
            result['shared_usb'] = self.usb.action(op, generation, usb_rows, self.owner,
                self._raw, app.PREFIX, park_menu=True)
            if op != 'focus':
                require(first_mutation is not None and usb_rows[0]['line'] < first_mutation and
                        resume_boundary is not None and usb_rows[1]['line'] > resume_boundary,
                        'shared USB pause/resume crossed paired firmware ownership')
            if op == 'quit':
                require(final_menu_mutation is not None and usb_rows[1]['line'] < usb_rows[2]['line'] < final_menu_mutation < final_menu_return < usb_rows[-1]['line'], 'shared USB final drain/Stop crossed MENU Park ownership')
        if states:
            self.view = copy.deepcopy(states[-1])
        return result

    def key(self, op, selection=None, *, input_source='uart'):
        # Physical launch/Stop is observed, never synthesized over UART. The caller
        # starts this exchange when the selected USB action first appears; its
        # original close/menu deadlines still apply from that observation.
        require(input_source == 'uart' or op in ('launch', 'stop') and
                input_source in ('usb-boot-keyboard', 'usb-gamepad') and
                self.input_mode == 'uart+shared-'+input_source,
                'physical action source differs from the selected USB input')
        require(not self.retired, 'paired App client retired')
        generation = self.view['native']['Generation']
        selected = None
        if op in ('launch', 'focus'):
            require(self._ready(self.view) and type(selection) is int and 0 <= selection < len(self.programs),
                    'Ready paired App and selected program required')
            selected = self.programs[selection]
            target = self.view['titles'].index(selected['title'])
            if op == 'launch':
                require(target == self.view['focus'], 'App focus differs from selected activation')
                payload, bound = b'\r', 100
            else:
                require(abs(target-self.view['focus']) == 1, 'one real focus change required')
                payload, bound = (b'\x1b[C' if target > self.view['focus'] else b'\x1b[D'), 5
        elif op in ('stop', 'quit'):
            require(self.view['native']['State'] == 'running' and self.view['session'] == 'active',
                    'paired return requires a live core')
            # Keep core close within 5s. Restoring the independently loaded
            # menu has its original 100s request, followed by 5s to park.
            payload, bound = (b's' if op == 'stop' else b'q'), 105 if op == 'stop' else 110
        else:
            raise ValueError('unsupported paired App action')
        return self._key(op, selection, selected, payload, bound, input_source)

    def focus_index(self, target):
        require(not self.retired and self._ready(self.view) and type(target) is int and
                0 <= target < len(self.view['titles']) and abs(target-self.view['focus']) == 1,
                'one real Ready library focus change required')
        selected = dict(title=self.view['titles'][target], identity=app.ZERO)
        payload = b'\x1b[C' if target > self.view['focus'] else b'\x1b[D'
        return self._key('focus',None,selected,payload,5,'uart')

    def _key(self, op, selection, selected, payload, bound, input_source):
        require(self.retained_reader_route is None or self.source_sequence is not None or op == 'focus',
                'retained source permits only the first menu; another configuration is unavailable')
        generation = self.view['native']['Generation']
        if input_source != 'uart':
            payload = b''
        require(self.active.acquire(blocking=False), 'paired App exchange already active')
        entry = dict(action=op, selection=selection, payload_hex=payload.hex(), bound_seconds=bound, status='issued')
        if input_source != 'uart':
            entry['input_source'] = input_source
        try:
            require(self.owns(), 'paired console claim lost')
            self.records.append(entry)
            self.record(copy.deepcopy(entry))
            before = self.now()
            phases = dict(closed_at=None, restored_at=None, last=before)
            def done(raw):
                require(type(raw) is bytes and len(raw) <= app.MAX_BYTES, 'paired transport capture exceeds bound')
                current = self.now()
                require(phases['last'] <= current < before+bound and self.owns(), 'paired polling clock/deadline/claim failed')
                phases['last'] = current
                if op in ('stop', 'quit'):
                    if phases['closed_at'] is None:
                        require(current < before+5, 'paired core close exceeded original 5s bound')
                        if any(re.fullmatch(rb'(?:NOTICE:[ \t]+)?FES_NANO_MASTER_STOP [^\r\n]+ complete=1 data=held\r?\n', line)
                               for line in raw.splitlines(keepends=True)):
                            phases['closed_at'] = current
                    if phases['closed_at'] is not None and phases['restored_at'] is None:
                        require(current < phases['closed_at']+100, 'paired menu restore exceeded original 100s bound')
                        for line in raw.splitlines(keepends=True):
                            if line.startswith(MENU) and line.endswith(b'\n'):
                                # Framing never commits menu evidence. Full strict
                                # identity/ordering checks still run in _consume.
                                if json.loads(line[len(MENU):]).get('event') == 'frame':
                                    phases['restored_at'] = current
                                    break
                    if op == 'quit' and phases['restored_at'] is not None:
                        require(current < phases['restored_at']+5, 'final menu park exceeded 5s bound')
                if not raw.endswith(b'\n'):
                    return False
                last = raw.splitlines()[-1].rstrip(b'\r')
                prefixes = (app.PREFIX, MENU, installer_view.PREFIX) if self.installer else (app.PREFIX, MENU)
                if not last.startswith(prefixes) and not EXIT.fullmatch(last):
                    return False
                framed = self._observations(raw)
                if op == 'quit':
                    return framed[-1]['kind'] == 'exit'
                if op in ('focus', 'stop'):
                    return ready_frame(framed, generation=generation if op == 'focus' else generation+1,
                                       title=selected['title'] if op == 'focus' else None,
                                       titles=self.catalogue_titles if self.installer else None)
                if framed[-1]['kind'] not in (('app','installer') if self.installer else ('app',)):
                    return False
                value = next((r['value'] for r in reversed(framed) if r['kind'] == 'app'), None)
                if value is None:
                    return False
                return value['native']['State'] == 'running' and value['session'] == 'active'
            self._raw = self.exchange(payload, bound, done)
            after = self.now()
            require(before <= after < before+bound and self.owns(), 'paired deadline/clock/claim failed')
            require(done(self._raw), 'paired action lacks a terminal observation')
            result = self._consume(self._observations(self._raw), op, generation, selected, input_source)
            entry.update(result, status='verified', raw_bytes=len(self._raw))
            self.record(copy.deepcopy(entry))
            if op == 'quit':
                self.menu.finish()
                self.retired = True
            return copy.deepcopy(entry)
        except BaseException as error:
            self.retired = True
            entry.update(status='failed', error=str(error))
            self.record(copy.deepcopy(entry))
            raise
        finally:
            self.active.release()


def exercise(client, settle=lambda _: None, *, during_play=None):
    require(callable(settle) and (during_play is None or callable(during_play)), 'bounded observer hooks required')
    cycles = []
    for index, selection in enumerate((0, 1, 0)):
        if client.view['titles'][client.view['focus']] != client.programs[selection]['title']:
            client.key('focus', selection)
        if client.usb is not None:
            settle(0.5)
        launch = client.key('launch', selection)
        if during_play is not None:
            during_play(index, client)
        if client.usb is not None:
            settle(0.5)
        returned = client.key('quit' if index == 2 else 'stop')
        cycles.append(dict(selection=selection, launch_generation=launch['states'][-1]['native']['Generation'],
                           return_generation=returned['exit_generation'] if index == 2 else
                           returned['states'][-1]['native']['Generation']))
    require(client.loads == 3 and client.retired and cycles[-1]['return_generation'] == 7,
            'paired menu/core cycle incomplete')
    return dict(passed=True, cycles=cycles, menu=client.menu.finish(), display='fpga-menu',
                fetch_activity_observed=True, shared_usb_reports=None if client.usb is None else client.usb.reports,
                shared_usb_polls=None if client.usb is None else client.usb.polls,
                input_controls_exercised=False, physical_display_verified=False,
                hardware_acceptance=False, ordinary_admission=False)
