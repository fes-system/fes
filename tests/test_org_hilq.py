"""Org policy, trial dispatch and evidence, without gh or Quartus."""
import base64
import hashlib
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts/powerboat'))
import org_hilq
import org_trial_runner

HEAD = 'a' * 40
FES = 'b' * 40
JT_CORES = ('mister.jtcps1', 'mister.jtcps2')
JT_THREE = ('mister.jtcps1', 'mister.jtcps15', 'mister.jtcps2')
JT_FOUR = (*JT_THREE, 'mister.jts16b')
JT_FIVE = (*JT_THREE, 'mister.jts16', 'mister.jts16b')
JT_SIX = (*JT_FIVE, 'mister.jts18')
JT_SEVEN = (*JT_THREE, 'mister.jtoutrun', 'mister.jts16', 'mister.jts16b', 'mister.jts18')
JT_EIGHT = (*JT_THREE, 'mister.jtharier', 'mister.jtoutrun', 'mister.jts16', 'mister.jts16b', 'mister.jts18')
JT_NINE = (*JT_EIGHT, 'mister.jtshanon')


def jt_plan(cores=JT_CORES):
    return {'repo': 'fes-system/jtcores', 'number': '4', 'head': HEAD,
            'fes_head': FES, 'core_ids': list(cores)}


def jt_timing():
    return {'package_timing_admission': True, 'all_reported_timing_pass': True,
            'unreviewed_failed_rules': 0, 'signoff_rules': 85,
            'timing_checks': [{'clock': 'HDMI_TX_CLK', 'type': 'Setup', 'corner': 'Slow fix4 100C Model',
                               'slack_ns': '0.961', 'tns_ns': '0.000'}],
            'reports_sha256': {'golden_top.sta.summary': 'd' * 64, 'golden_top.tq.drc.signoff.rpt': 'e' * 64}}


class PolicyTests(unittest.TestCase):
    def test_jtcores_build_inputs_and_diagnostics(self):
        project = 'fes/ports/mister.jtcps1/'
        for path in ('fes/ports/mister.jtcps2/jtframe_pole.v',
                     'fes/ports/mister.jtcps15/mappers.inc',
                     'fes/ports/mister.jtcps15/fes/signoff.toml',
                     project + 'fes/signoff.toml', project + 'fes/sdram.toml', project + 'fes/ddram.toml',
                     project + 'mem_ports.inc', project + 'microrom.mem', project + 'font0.hex',
                     project + 'fes/pll_reconfig_profiles.json', project + 'files.qip', project + 'pll.sdc'):
            with self.subTest(path=path):
                result = org_hilq.classify('jtcores', [path])
                self.assertEqual((result['requirement'], result['state']), ('DE25 trial build', 'QUEUED'))
        # Upstream syncs / root / cores / modules outside fes/ports/<core>/ do not rebuild snapshots.
        for path in ('rtl/top.sv', 'cores/cps2/hdl/video.v', 'cores/cps15/hdl/jtcps15_game.v',
                     'modules/jtframe/hdl/jtframe_board.v', 'fes/export.py', 'fes/ports/README.md'):
            with self.subTest(na_path=path):
                result = org_hilq.classify('jtcores', [path])
                self.assertEqual((result['requirement'], result['state']), ('none', 'N/A'))
        # jtcores#4 records kit results and adds stand-alone diagnostic media.
        paths = ['fes/diagnostic/FES FM Check.mra', 'fes/diagnostic/FES OKI Check.mra',
                 'fes/diagnostic/README.md', 'fes/diagnostic/make_audio.py', 'fes/diagnostic/test.sh',
                 'fes/tested.toml']
        self.assertEqual(org_hilq.classify('jtcores', paths)['state'], 'N/A')
        paths += ['fes/diagnostic/diagnostic_tb.sv', 'fes/sim/pole_tb.sv', 'fes/sdram/sdram_tb.sv', 'tests/rtl/cpu.v',
                  project + 'fes/port.toml', project + 'fes/licenses.json', project + 'tests/tb.sv',
                  project + 'fes/diagnostic/tb.sv']
        self.assertEqual(org_hilq.classify('jtcores', paths)['state'], 'N/A')
        self.assertEqual(org_hilq.classify('jtcores-tools', ['rtl/top.sv'])['state'], 'NEEDS_POLICY')

    def test_jtcores_upstream_sync_never_queries_ports_or_dispatches(self):
        with tempfile.TemporaryDirectory() as d:
            q = Path(d)
            calls, starts = [], []
            def sh(*args):
                calls.append(args)
                if args[1:3] == ('repo', 'list'): out = 'jtcores\n'
                elif args[1] == 'api' and any('pulls?state=open' in str(a) for a in args):
                    out = (json.dumps({'number': 7, 'title': 'Sync from upstream', 'head': {'sha': HEAD},
                                       'base': {'sha': FES}, 'draft': False, 'labels': [], 'changed_files': 2}) + '\n'
                           if any('jtcores' in str(a) for a in args) else '')
                elif args[1] == 'api' and any('/files' in str(a) for a in args):
                    out = 'cores/cps2/hdl/video.v\t\nmodules/jtframe/hdl/jtframe_board.v\t\n'
                else:
                    raise AssertionError(f'unexpected gh call: {args}')
                return subprocess.CompletedProcess(args, 0, out, '')
            with patch.object(org_hilq.shutil, 'disk_usage', return_value=types.SimpleNamespace(free=100 * 2**30)):
                state = org_hilq.tick(q, sh, lambda p: [], lambda u: False, lambda *a: starts.append(a) or True, [])
            self.assertNotIn('poll_error', state)
            entry = state['prs']['fes-system/jtcores#7']
            self.assertEqual((entry['requirement'], entry['state']), ('none', 'N/A'))
            self.assertFalse(starts)
            self.assertFalse(any('contents/fes/ports' in str(a) for call in calls for a in call))

    def test_compiled_files_and_nonbuilt_changes(self):
        for path in ('rtl/cpu.sv', 'src/core.v', 'a/source.vhd', 'core.qip', 'pll.sdc',
                     'fes/signoff.toml', 'fes/sdram.toml', 'fes/ddram.toml', 'hdl/params.inc'):
            self.assertTrue(org_hilq.compiled_path(path), path)
            self.assertEqual(org_hilq.classify('C64_MiSTer', [path])['state'], 'QUEUED')
        for path in ('README.md', '.github/workflows/test.yml', 'docs/wave.sv', 'tests/cpu.sv',
                     '.gitmodules', 'fes/port.toml', 'fes/licenses.json'):
            self.assertFalse(org_hilq.compiled_path(path), path)
            self.assertEqual(org_hilq.classify('C64_MiSTer', [path])['state'], 'N/A')

    def test_repo_policy_and_pins(self):
        self.assertEqual(org_hilq.classify('website', ['index.html'])['state'], 'N/A')
        self.assertEqual(org_hilq.classify('fes-distribution', [])['requirement'], 'HIL at pin/nightly')
        self.assertEqual(org_hilq.classify('fes-amiga', [], native_family=True)['requirement'], 'HIL at pin/nightly')
        self.assertEqual(org_hilq.classify('fes-tooling', [])['state'], 'NEEDS_POLICY')
        self.assertTrue(org_hilq.classify('fes-distribution', ['config/cores.toml'])['pin'])
        self.assertTrue(org_hilq.classify('fes-distribution', ['config/fes.toml'])['pin'])
        self.assertTrue(org_hilq.classify('fes', ['config/cores.toml'])['pin'])
        self.assertIsNone(org_hilq.classify('fes', ['rtl/a.sv']))
        self.assertEqual(org_hilq.classify('unknown', [])['state'], 'NEEDS_POLICY')

    def test_refresh_uses_namespaced_keys_and_fes_pin(self):
        state = {'prs': {}}
        prs = {'C64_MiSTer': [{'number': 42, 'headRefOid': HEAD, 'paths': ['rtl/a.v'], 'title': 'change'}]}
        fes = [{'number': 42, 'headRefOid': FES, 'files': [{'path': 'config/cores.toml'}]}]
        org_hilq.refresh(state, prs, fes)
        self.assertEqual(set(state['prs']), {'fes-system/fes#42', 'fes-system/C64_MiSTer#42'})
        self.assertEqual(state['prs']['fes-system/fes#42']['state'], 'N/A')

    def test_owner_held_pr_is_not_dispatched_until_released(self):
        row = {'number': 9, 'headRefOid': HEAD, 'title': 'x', 'paths': ['rtl/a.sv'], 'isDraft': False}
        held = {**row, 'labels': [{'name': 'lane:deano'}]}
        state = org_hilq.refresh({'prs': {}}, {'C64_MiSTer': [held]}, [])
        entry = state['prs']['fes-system/C64_MiSTer#9']
        self.assertEqual(entry['state'], 'DRAFT'); self.assertIn('lane:deano', entry['reason'])
        disk = types.SimpleNamespace(free=100 * 2**30)
        with patch.object(org_hilq.shutil, 'disk_usage', return_value=disk):
            org_hilq.dispatch(state, Path('/work'), None, lambda prefix: [], lambda *a: self.fail('dispatched'))
        entry = org_hilq.refresh(state, {'C64_MiSTer': [row]}, [])['prs']['fes-system/C64_MiSTer#9']
        self.assertEqual(entry['state'], 'QUEUED'); self.assertNotIn('lane:deano', entry['reason'])

    def test_family_contract_must_match_exact_head(self):
        contract = f'version=1\nfamily="amiga"\nfes_ref="{FES}"\ncores=["fes.amiga"]\n'
        calls = []
        def sh(*args):
            calls.append(args)
            return subprocess.CompletedProcess(args, 0, base64.b64encode(contract.encode()).decode(), '')
        self.assertTrue(org_hilq.native_family_at_head(sh, 'fes-amiga', HEAD))
        self.assertIn(f'?ref={HEAD}', calls[0][2])
        self.assertFalse(org_hilq.native_family_at_head(sh, 'fes-tooling', HEAD))
        def missing(*args): return subprocess.CompletedProcess(args, 1, '', 'HTTP 404')
        self.assertFalse(org_hilq.native_family_at_head(missing, 'fes-amiga', HEAD))
        readme_sh = lambda *args: (subprocess.CompletedProcess(args, 1, '', 'HTTP 404') if 'contents/fes/core.toml' in args[2]
                                   else subprocess.CompletedProcess(args, 0, base64.b64encode(b'A native core family repository for FES').decode(), ''))
        self.assertTrue(org_hilq.native_family_at_head(readme_sh, 'fes-amiga', HEAD))
        agents_text = (b'Replace standalone CI with the [family workflow]'
                       b'(https://github.com/fes-system/fes/blob/main/docs/native-core-repos.md).\n'
                       b'Hardware testing is due at the distribution pin.\n')
        def agents_sh(*args):
            if 'contents/fes/core.toml' in args[2] or 'contents/README.md' in args[2]:
                return subprocess.CompletedProcess(args, 1, '', 'HTTP 404')
            return subprocess.CompletedProcess(args, 0, base64.b64encode(agents_text).decode(), '')
        self.assertTrue(org_hilq.native_family_at_head(agents_sh, 'fes-nds', HEAD))
        pce_agents = (b'Follow the [shared FES rules]'
                      b'(https://github.com/fes-system/fes/blob/main/AGENTS.md#pr-workflow-lanes-merge-gate-review-stacks-hil-ops)\n'
                      b'Both jobs of `PC Engine CI` must pass. Kit HIL belongs at the\n'
                      b'distribution pin.\n')
        def pce_sh(*args):
            if 'contents/fes/core.toml' in args[2] or 'contents/README.md' in args[2]:
                return subprocess.CompletedProcess(args, 1, '', 'HTTP 404')
            return subprocess.CompletedProcess(args, 0, base64.b64encode(pce_agents).decode(), '')
        self.assertTrue(org_hilq.native_family_at_head(pce_sh, 'fes-pce', HEAD))
        weak_sh = lambda *args: (subprocess.CompletedProcess(args, 1, '', 'HTTP 404') if 'contents/fes/core.toml' in args[2] or 'contents/README.md' in args[2]
                                 else subprocess.CompletedProcess(args, 0, base64.b64encode(b'Hardware testing is due at the distribution pin.').decode(), ''))
        self.assertFalse(org_hilq.native_family_at_head(weak_sh, 'fes-tooling', HEAD))
        bare_pin = lambda *args: (subprocess.CompletedProcess(args, 1, '', 'HTTP 404') if 'contents/fes/core.toml' in args[2] or 'contents/README.md' in args[2]
                                  else subprocess.CompletedProcess(args, 0, base64.b64encode(b'Kit HIL belongs at the distribution pin.').decode(), ''))
        self.assertFalse(org_hilq.native_family_at_head(bare_pin, 'fes-tooling', HEAD))

    def test_cached_paths_require_same_head_and_base(self):
        calls = []
        def sh(*args):
            calls.append(args)
            if args[1] == 'api' and any('pulls?state=open' in str(a) for a in args):
                out = json.dumps({'number': 9, 'title': 'x', 'head': {'sha': HEAD}, 'base': {'sha': FES},
                                  'draft': False, 'labels': [], 'changed_files': 1}) + '\n'
            else: out = 'rtl/new.sv\t\n'
            return subprocess.CompletedProcess(args, 0, out, '')
        old = {'fes-system/C64_MiSTer#9': {'head': HEAD, 'base': FES, 'paths': ['rtl/old.sv']}}
        self.assertEqual(org_hilq.pull_requests(sh, 'C64_MiSTer', old)[0]['paths'], ['rtl/old.sv'])
        self.assertEqual(len(calls), 1)
        old['fes-system/C64_MiSTer#9']['base'] = 'c' * 40
        self.assertEqual(org_hilq.pull_requests(sh, 'C64_MiSTer', old)[0]['paths'], ['rtl/new.sv'])
        self.assertIn('--paginate', calls[-1])

    def test_native_family_cache_invalidates_when_policy_version_changes(self):
        pr_json = json.dumps({'number': 9, 'title': 'x', 'head': {'sha': HEAD}, 'base': {'sha': FES},
                              'draft': False, 'labels': [], 'changed_files': 1}) + '\n'
        agents = b'See docs/native-core-repos.md. Hardware testing is due at the distribution pin.'
        def sh(*args):
            if any('pulls?state=open' in str(a) for a in args):
                return subprocess.CompletedProcess(args, 0, pr_json, '')
            if any('contents/fes/core.toml' in str(a) for a in args) or any('contents/README.md' in str(a) for a in args):
                return subprocess.CompletedProcess(args, 1, '', 'HTTP 404')
            if any('contents/AGENTS.md' in str(a) for a in args):
                return subprocess.CompletedProcess(args, 0, base64.b64encode(agents).decode(), '')
            raise AssertionError(args)
        old = {'fes-system/fes-nds#9': {'head': HEAD, 'base': FES, 'paths': ['README.md'], 'native_family': False, 'native_family_version': 2}}
        pr = org_hilq.pull_requests(sh, 'fes-nds', old)[0]
        self.assertTrue(pr['native_family'])
        self.assertEqual(pr['native_family_version'], org_hilq.NATIVE_FAMILY_VERSION)

    def test_incomplete_file_listing_fails_closed(self):
        def sh(*args):
            if args[1] == 'api' and any('pulls?state=open' in str(a) for a in args):
                out = json.dumps({'number': 9, 'title': 'x', 'head': {'sha': HEAD}, 'base': {'sha': FES},
                                  'draft': False, 'labels': [], 'changed_files': 2}) + '\n'
            else: out = 'README.md\t\n'
            return subprocess.CompletedProcess(args, 0, out, '')
        with self.assertRaisesRegex(ValueError, 'incomplete changed-file list'):
            org_hilq.pull_requests(sh, 'C64_MiSTer')

    def test_complete_fes_scan_records_pin_without_touching_numeric_queue(self):
        with tempfile.TemporaryDirectory() as d:
            q = Path(d); (q / 'queue.json').write_text('{"42": {"sentinel": true}}')
            def sh(*args):
                if args[1:3] == ('repo', 'list'): out = 'fes\n'
                elif args[1] == 'api' and any('pulls?state=open' in str(a) for a in args):
                    out = json.dumps({'number': 101, 'title': 'pin', 'head': {'sha': HEAD}, 'base': {'sha': FES},
                                      'draft': False, 'labels': [], 'changed_files': 1}) + '\n'
                else: out = 'config/cores.toml\t\n'
                return subprocess.CompletedProcess(args, 0, out, '')
            state = org_hilq.tick(q, sh, lambda p: [], lambda u: False, lambda *a: True, [])
            self.assertEqual(state['prs']['fes-system/fes#101']['state'], 'N/A')
            self.assertTrue(state['prs']['fes-system/fes#101']['pin'])
            self.assertEqual(json.loads((q / 'queue.json').read_text()), {'42': {'sentinel': True}})

    def test_gh_discovery_and_paginated_paths(self):
        calls = []
        def sh(*args):
            calls.append(args)
            if args[1:3] == ('repo', 'list'): out = 'fes\nC64_MiSTer\nwebsite\n'
            elif args[1] == 'api' and any('pulls?state=open' in str(a) for a in args):
                out = json.dumps({'number': 9, 'title': 'x', 'head': {'sha': HEAD}, 'base': {'sha': FES},
                                  'draft': False, 'labels': [], 'changed_files': 1}) + '\n'
            else: out = 'rtl/cpu.sv\told/cpu.v\n'
            return subprocess.CompletedProcess(args, 0, out, '')
        self.assertEqual(org_hilq.discover(sh), ['C64_MiSTer', 'website'])
        prs = org_hilq.pull_requests(sh, 'C64_MiSTer')
        self.assertEqual(prs[0]['paths'], ['rtl/cpu.sv', 'old/cpu.v'])
        self.assertIn('--paginate', calls[-1])


class DispatchTests(unittest.TestCase):
    def test_jtcores_dispatch_binds_full_tree_and_caches_by_head(self):
        key = 'fes-system/jtcores#4'
        state = {'prs': {key: {'head': HEAD, 'state': 'NEEDS_POLICY', 'requirement': 'needs policy'}}}
        # A change in one export still requires every project at this SHA.
        pr = {'number': 4, 'headRefOid': HEAD, 'paths': ['fes/ports/mister.jtcps1/jtframe_pole.v']}
        starts, calls = [], []
        def sh(*args):
            if 'jtcores' in args[2]:
                calls.append(args[2])
                cores = JT_THREE if pr['headRefOid'] == HEAD else JT_CORES
                rows = [{'type': 'dir', 'name': core} for core in reversed(cores)]
                return subprocess.CompletedProcess(args, 0, json.dumps(rows), '')
            return subprocess.CompletedProcess(args, 0, FES + '\n', '')
        def dispatch():
            org_hilq.refresh(state, {'jtcores': [pr]}, [])
            org_hilq.dispatch(state, Path('/work'), sh, lambda prefix: [], lambda *args: starts.append(args) or True)
            return state['prs'][key]
        with patch.object(org_hilq.shutil, 'disk_usage', return_value=types.SimpleNamespace(free=100 * 2**30)):
            self.assertEqual(dispatch()['state'], 'RUNNING')
            self.assertEqual(dispatch()['core_ids'], list(JT_THREE))
            self.assertEqual(len(starts), 1)
            self.assertEqual(starts[0][-5:], ('/work/de25-seal-remote.sh', f'org-jtcores-4-{HEAD[:8]}',
                                              FES, f'de25:org-jtcores-4@{HEAD}', 'core'))
            state['prs'][key]['state'] = 'QUEUED'
            self.assertEqual(dispatch()['core_ids'], list(JT_THREE))
            pr['headRefOid'] = FES
            self.assertEqual(dispatch()['core_ids'], list(JT_CORES))
            self.assertEqual(calls, [f'repos/fes-system/jtcores/contents/fes/ports?ref={h}' for h in (HEAD, FES)])

    def test_jtcores_rejects_unknown_incomplete_or_non_tree_exports(self):
        rows = [{'name': core, 'type': 'dir'} for core in JT_CORES]
        for invalid in (rows[:1], rows + rows, rows + [{'name': 'other', 'type': 'dir'}],
                        [rows[0], {**rows[1], 'type': 'file'}], {}):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                org_hilq.bind_jt_projects({'repo': 'fes-system/jtcores', 'head': HEAD},
                                         lambda *a: subprocess.CompletedProcess(a, 0, json.dumps(invalid), ''))

    def test_jtcores_requires_both_exact_trials_and_intact_evidence(self):
        def collect(build, evidence, tamper=False, cores=JT_CORES, sh=None):
            proof = build / 'trials.json'
            proof.write_text(json.dumps(evidence))
            sha = hashlib.sha256(proof.read_bytes()).hexdigest()
            (build / 'seal.result').write_text(f'DONE {proof} {sha} fes.org-trial\n')
            if tamper:
                proof.write_bytes(proof.read_bytes() + b'\n')
            entry = {'repo': 'fes-system/jtcores', 'number': 4, 'head': HEAD, 'fes_head': FES,
                     'state': 'RUNNING', 'unit': 'u', 'build_dir': str(build)}
            if cores: entry['core_ids'] = list(cores)
            org_hilq.collect({'prs': {'fes-system/jtcores#4': entry}}, lambda unit: False, sh=sh)
            return entry['state']

        one, two = [{'core_id': core, 'head': HEAD, 'fes_head': FES, 'upstream_commit': 'c' * 40,
                     'licenses_sha256': str(index) * 64, 'timing': jt_timing()}
                    for index, core in enumerate(JT_CORES)]
        valid = {**jt_plan(), 'trials': [one, two]}
        with tempfile.TemporaryDirectory() as d:
            b = Path(d)
            self.assertEqual(collect(b, valid), 'PASS')
            self.assertEqual(collect(b, valid, cores=None), 'FAIL')
            def old_sh(*args):
                rows = [{'name': core, 'type': 'dir'} for core in JT_CORES]
                return subprocess.CompletedProcess(args, 0, json.dumps(rows), '')
            self.assertEqual(collect(b, valid, cores=None, sh=old_sh), 'PASS')
            middle = {**one, 'core_id': JT_THREE[1]}
            triple = {**jt_plan(JT_THREE), 'trials': [one, middle, two]}
            self.assertEqual(collect(b, triple, cores=JT_THREE), 'PASS')
            self.assertEqual(collect(b, valid, cores=JT_THREE), 'FAIL')
            self.assertEqual(collect(b, triple), 'FAIL')
            sega = {**one, 'core_id': JT_FOUR[-1], 'licenses_sha256': '3'*64}
            four = {**jt_plan(JT_FOUR), 'trials': [one, middle, two, sega]}
            self.assertEqual(collect(b, four, cores=JT_FOUR), 'PASS')
            self.assertEqual(collect(b, triple, cores=JT_FOUR), 'FAIL')
            self.assertEqual(collect(b, four, cores=JT_THREE), 'FAIL')
            for trials in ([one, middle, two], [one, middle, two, two],
                           [one, middle, two, {**sega, 'head': FES}]):
                self.assertEqual(collect(b, {**four, 'trials': trials}, cores=JT_FOUR), 'FAIL')
            bad = {**middle, 'timing': {**jt_timing(), 'unreviewed_failed_rules': 1}}
            for trials in ([one, two], [one, bad, two], [one, two, middle], [one, one, two]):
                self.assertEqual(collect(b, {**triple, 'trials': trials}, cores=JT_THREE), 'FAIL')
            self.assertEqual(collect(b, valid, tamper=True), 'FAIL')
            for change in ({'repo': 'fes-system/other'}, {'number': '5'}, {'head': FES}, {'fes_head': HEAD},
                           {'trials': [one]}, {'trials': [one, one]},
                           {'trials': [one], 'core_ids': [one['core_id']]}):
                with self.subTest(change=change):
                    self.assertEqual(collect(b, {**valid, **change}), 'FAIL')
            for field, value in (('core_id', 'mister.other'), ('head', FES), ('fes_head', HEAD),
                                 ('upstream_commit', ''), ('licenses_sha256', 'bad')):
                with self.subTest(field=field):
                    self.assertEqual(collect(b, {**valid, 'trials': [one, {**two, field: value}]}), 'FAIL')
            for field, value in (('package_timing_admission', False), ('all_reported_timing_pass', False),
                                 ('unreviewed_failed_rules', 1), ('signoff_rules', 0), ('timing_checks', []),
                                 ('reports_sha256', {'golden_top.sta.summary': 'd' * 64}),
                                 ('reports_sha256', {**jt_timing()['reports_sha256'], 'golden_top.sta.summary': 'bad'})):
                with self.subTest(field=field):
                    bad = {**one, 'timing': {**jt_timing(), field: value}}
                    self.assertEqual(collect(b, {**valid, 'trials': [bad, two]}), 'FAIL')

    def entry(self):
        return {'repo': 'fes-system/C64_MiSTer', 'number': 9, 'head': HEAD, 'title': 'change',
                **org_hilq.classify('C64_MiSTer', ['rtl/a.sv'])}

    def test_dispatch_serializes_and_records_selected_fes_head(self):
        state = {'prs': {'fes-system/C64_MiSTer#9': self.entry()}}
        starts = []
        def sh(*args): return subprocess.CompletedProcess(args, 0, FES + '\n', '')
        disk = types.SimpleNamespace(free=100 * 2**30)
        with patch.object(org_hilq.shutil, 'disk_usage', return_value=disk):
            org_hilq.dispatch(state, Path('/work'), sh, lambda prefix: [], lambda *args: starts.append(args) or True)
        entry = next(iter(state['prs'].values()))
        self.assertEqual(entry['state'], 'RUNNING'); self.assertEqual(entry['fes_head'], FES)
        self.assertIn(f'de25:org-C64_MiSTer-9@{HEAD}', starts[0])
        self.assertIn('/work/de25-seal-remote.sh', starts[0])
        state2 = {'prs': {'x': self.entry()}}
        with patch.object(org_hilq.shutil, 'disk_usage', return_value=disk):
            org_hilq.dispatch(state2, Path('/work'), sh, lambda prefix: ['lander-seal-1.service'], lambda *args: self.fail('overlap'))
        self.assertEqual(state2['prs']['x']['state'], 'QUEUED')

    def test_result_requires_matching_package_and_admission(self):
        with tempfile.TemporaryDirectory() as d:
            b = Path(d); (b / 'logs').mkdir(); pkg = b / 'a.fcore'
            body = f'[core]\nid="mister.c64"\n[source]\nrevision="{HEAD}"\nrepository="https://github.com/fes-system/C64_MiSTer"\n[build]\nrevision="{FES}"\n'.encode()
            with tarfile.open(pkg, 'w') as archive:
                info = tarfile.TarInfo('manifest.toml'); info.size = len(body); archive.addfile(info, io.BytesIO(body))
            sha = hashlib.sha256(pkg.read_bytes()).hexdigest()
            (b / 'seal.result').write_text(f'DONE {pkg} {sha} fes.org-trial\n')
            evidence = {'repo': 'fes-system/C64_MiSTer', 'head': HEAD, 'fes_head': FES, 'core_id': 'mister.c64',
                        'package_sha256': sha, 'timing_admitted': True, 'signoff_admitted': True}
            (b / 'logs/org-trial-result.json').write_text(json.dumps(evidence))
            (b / 'logs/org-trial-summary.json').write_text(json.dumps({'revision': FES, 'classification': 'trial-package-candidate', 'package_timing_admission': True}))
            (b / 'logs/org-trial-timing.json').write_text(json.dumps({'package_timing_admission': True, 'all_reported_timing_pass': True, 'unreviewed_failed_rules': 0}))
            entry = {**self.entry(), 'state': 'RUNNING', 'unit': 'u', 'build_dir': str(b), 'fes_head': FES}
            state = {'prs': {'x': entry}}
            org_hilq.collect(state, lambda u: False)
            self.assertEqual(entry['state'], 'PASS')
            entry['state'] = 'RUNNING'; evidence['signoff_admitted'] = False
            (b / 'logs/org-trial-result.json').write_text(json.dumps(evidence))
            org_hilq.collect(state, lambda u: False)
            self.assertEqual(entry['state'], 'FAIL')

    def test_failed_host_waits_but_timing_failure_is_terminal(self):
        with tempfile.TemporaryDirectory() as d:
            b = Path(d); e = {**self.entry(), 'state': 'RUNNING', 'unit': 'u', 'build_dir': str(b), 'fes_head': FES, 'attempts': 1}
            state = {'prs': {'x': e}}
            (b / 'seal.result').write_text('FAIL no eligible DE25 host')
            org_hilq.collect(state, lambda u: False, now=100)
            self.assertEqual(e['state'], 'WAITING'); self.assertEqual(e['retry_at'], 340)
            e['state'] = 'RUNNING'; (b / 'seal.result').write_text('FAIL timing not admitted')
            org_hilq.collect(state, lambda u: False, now=100)
            self.assertEqual(e['state'], 'FAIL')


    def test_poll_error_marks_old_pass_stale_and_next_poll_recovers(self):
        with tempfile.TemporaryDirectory() as d:
            q = Path(d)
            old = {**self.entry(), 'state': 'PASS', 'head': HEAD}
            (q / 'org-queue.json').write_text(json.dumps({'prs': {'fes-system/C64_MiSTer#9': old}}))
            def failed(*args): return subprocess.CompletedProcess(args, 1, '', 'offline')
            state = org_hilq.tick(q, failed, lambda p: [], lambda u: False, lambda *a: True, [])
            self.assertEqual(state['prs']['fes-system/C64_MiSTer#9']['state'], 'STALE')
            self.assertIn('POLL ERROR', (q / 'org-board.txt').read_text())
            prs = {'C64_MiSTer': [{'number': 9, 'headRefOid': HEAD, 'paths': ['rtl/a.sv']}]}
            org_hilq.refresh(state, prs, [])
            self.assertEqual(state['prs']['fes-system/C64_MiSTer#9']['state'], 'PASS')


class TrialRunnerTests(unittest.TestCase):
    def test_jtcores_exact_head_binds_all_shared_manifests(self):
        project_ids = list(JT_CORES)
        manifests = {f'{HEAD}:fes/ports/{core}/fes/port.toml': core for core in JT_NINE}
        root = ''
        pr_head = HEAD
        def run(*args, **kwargs):
            if 'refs/trial/pr^{commit}' in args: return pr_head
            if 'HEAD' in args: return FES
            if 'ls-tree' in args:
                if args[-1] == 'fes/port.toml':
                    self.assertIn(HEAD, args)
                    return root
                self.assertEqual(args[-1], f'{HEAD}:fes/ports')
                return '\n'.join(project_ids)
            if 'show' in args: return f'core_id="{manifests[args[-1]]}"'
            return ''

        with tempfile.TemporaryDirectory() as d, patch.object(org_trial_runner, 'run', side_effect=run), \
             patch.object(org_trial_runner, 'check_jtcores') as check, \
             patch.dict(os.environ, {'SEAL_Q': d, 'SEAL_R': d, 'DE25_SEAL_PHASE': 'preflight'}), \
             patch.object(sys, 'argv', ['runner', 'org-jtcores-4', FES, f'de25:org-jtcores-4@{HEAD}', 'core']):
            b = Path(d) / 'builds' / f'org-jtcores-4-{FES[:8]}'
            org_trial_runner.main()
            check.assert_called_once_with(b, jt_plan())
            self.assertEqual(json.loads((b / 'org-trial-plan.json').read_text()), jt_plan())
            pr_head = FES
            with self.assertRaises(ValueError): org_trial_runner.main()
            pr_head = HEAD
            root = 'fes/port.toml'
            with self.assertRaises(ValueError): org_trial_runner.main()
            root = ''
            project_ids.pop()
            with self.assertRaises(ValueError): org_trial_runner.main()
            project_ids.append(JT_CORES[1])
            manifests[f'{HEAD}:fes/ports/{JT_CORES[1]}/fes/port.toml'] = JT_CORES[0]
            with self.assertRaises(ValueError): org_trial_runner.main()
            check.assert_called_once()
            manifests[f'{HEAD}:fes/ports/{JT_CORES[1]}/fes/port.toml'] = JT_CORES[1]
            project_ids[:] = JT_THREE
            org_trial_runner.main()
            check.assert_called_with(b, jt_plan(JT_THREE))
            for group in (JT_FIVE, JT_SIX, JT_SEVEN, JT_EIGHT, JT_NINE):
                project_ids[:] = group
                org_trial_runner.main()
                check.assert_called_with(b, jt_plan(group))
            for bad in (JT_SIX[::-1], (*JT_FOUR, 'mister.jts18'), (*JT_SIX, 'mister.jtbad'),
                        (*JT_SIX, 'mister.jtoutrun'), JT_EIGHT[::-1], (*JT_EIGHT, 'mister.jtbad'),
                        JT_NINE[::-1], (*JT_NINE, 'mister.jtbad')):
                project_ids[:] = bad
                with self.assertRaises(ValueError): org_trial_runner.main()
            project_ids[:] = JT_FOUR
            org_trial_runner.main()
            check.assert_called_with(b, jt_plan(JT_FOUR))
            os.environ['DE25_SEAL_PHASE'] = 'fit'
            with patch.object(org_trial_runner, 'fit') as fit:
                org_trial_runner.main()
                fit.assert_called_once_with(b, jt_plan(JT_FOUR))
                for cores in (JT_CORES[:1], JT_CORES, JT_THREE, JT_FOUR[::-1]):
                    (b / 'org-trial-plan.json').write_text(json.dumps(jt_plan(cores)))
                    with self.assertRaisesRegex(ValueError, 'plan mismatch'): org_trial_runner.main()
                fit.assert_called_once()

    def test_jtcores_compile_only_reviews_all_and_returns_one_receipt(self):
        repo = 'https://github.com/fes-system/jtcores'
        checked, built = [], []
        def prepare(core_id, url, head, work, **kwargs):
            self.assertEqual((url, head), (repo, HEAD))
            self.assertEqual(producer.mister_port.fetch(url, head, work), b / 'port.git')
            return types.SimpleNamespace(tree=work / 'port', core_id=core_id, upstream_commit='c' * 40,
                                         licenses_sha256='f' * 64)
        def build(tree, *, core_id, port, compile_only, output, **kwargs):
            self.assertIs(compile_only, True)
            self.assertEqual((tree, core_id), (port.tree, port.core_id))
            built.append(core_id)
            (output / 'signoff').mkdir(parents=True)
            summary = {'revision': FES, 'classification': 'de25-mister_shell-compile-candidate'}
            inputs = {'core_id': core_id, 'port_commit': HEAD, 'port_repo': repo, 'seed': 1,
                      'port_upstream_commit': port.upstream_commit, 'port_licenses_sha256': port.licenses_sha256}
            (output / 'build-summary.json').write_text(json.dumps(summary))
            (output / 'build-inputs.json').write_text(json.dumps({'parameters': inputs}))
            return output
        def timing(directory, quartus_root, vendor_archive, *, builder):
            self.assertEqual((directory.name, quartus_root, vendor_archive), ('signoff', '/pro', Path('/vendor.zip')))
            return {**jt_timing(), 'package_timing_admission': built[-1] != failed_core}
        def run(*args, **kwargs):
            if 'status' in args: return ''
            return HEAD if 'refs/trial/pr^{commit}' in args else FES
        producer = types.SimpleNamespace(mister_port=types.SimpleNamespace(fetch=None), prepare=prepare,
                                         check=lambda source: checked.append(source.core_id),
                                         shell=lambda: types.SimpleNamespace(build_port=build))
        common = types.SimpleNamespace(authenticate_tools=lambda *a: ({'quartus': Path('/pro/quartus')}, None))
        modules = {'boards.de25nano.producers': types.SimpleNamespace(
            build_mister_port_package=producer, build_menu_package=common,
            trial_reviews=types.SimpleNamespace(timing_evidence=timing))}
        with patch.dict(sys.modules, modules), patch.object(org_trial_runner, 'run', side_effect=run), \
             patch.dict(os.environ, {'QUARTUS_ROOTDIR': '/pro', 'FES_DE25_VENDOR_ARCHIVE': '/vendor.zip'}):
            for cores, failed_core in ((JT_CORES, None), (JT_CORES, JT_CORES[-1]),
                                       (JT_THREE, None), (JT_THREE, JT_THREE[1]),
                                       (JT_FOUR, None), (JT_FOUR, JT_FOUR[-1]),
                                       (JT_FIVE, None), (JT_FIVE, 'mister.jts16'),
                                       (JT_SIX, None), (JT_SIX, 'mister.jts18'),
                                       (JT_SEVEN, None), (JT_SEVEN, 'mister.jtoutrun'),
                                       (JT_EIGHT, None), (JT_EIGHT, 'mister.jtharier'),
                                       (JT_NINE, None), (JT_NINE, 'mister.jtshanon')):
                with self.subTest(cores=cores, failed_core=failed_core), tempfile.TemporaryDirectory() as d:
                    b = Path(d)
                    (b / 'logs').mkdir()
                    built.clear()
                    checked.clear()
                    plan = jt_plan(cores)
                    org_trial_runner.check_jtcores(b, plan)
                    self.assertEqual(checked, list(cores))
                    self.assertFalse(built)
                    checked.clear()
                    if failed_core:
                        with self.assertRaises(ValueError): org_trial_runner.fit(b, plan)
                        self.assertFalse((b / 'seal.result').exists())
                    else:
                        org_trial_runner.fit(b, plan)
                        evidence = org_hilq.evidence_for({**plan, 'number': 4, 'build_dir': d})
                        self.assertEqual([t['core_id'] for t in evidence['trials']], list(cores))
                    self.assertFalse(list(b.rglob('*.fcore')))
                    expected = list(cores[:cores.index(failed_core) + 1] if failed_core else cores)
                    self.assertEqual(checked, expected)
                    self.assertEqual(built, expected)

    def test_cleanup_keeps_evidence_and_drops_trees(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            def git(*args): subprocess.run(['git', '-C', str(root / 'fes'), '-c', 'user.name=t', '-c', 'user.email=t@t', *args],
                                           check=True, capture_output=True)
            (root / 'fes').mkdir(); git('init', '-q'); git('commit', '-q', '--allow-empty', '-m', 'x')
            b = root / 'build'
            for name in ('logs', 'package-out/x', 'port.git', 'mister.jtcps1-abc/proof/signoff'): (b / name).mkdir(parents=True)
            git('worktree', 'add', '-q', '--detach', str(b / 'wt-seal'))
            (b / 'package-out/x/core.fcore').write_text('pkg'); (b / 'seal.result').write_text('DONE')
            signoff = b / 'mister.jtcps1-abc/proof/signoff'
            (signoff / 'golden_top.sta.summary').write_text('slack'); (signoff / 'big.qdb').write_text('big')
            with self.assertRaisesRegex(ValueError, 'unowned'): org_trial_runner.cleanup(b, root / 'fes')
            self.assertTrue(signoff.exists())
            (b / 'OWNER').write_text('owner: hilq / FES / org trial\nwhen: the trial ends\n')
            busy = subprocess.Popen(['sleep', '60'], cwd=signoff)
            try:
                with self.assertRaisesRegex(RuntimeError, 'in use'): org_trial_runner.cleanup(b, root / 'fes')
                self.assertTrue(signoff.exists())
            finally:
                busy.kill(); busy.wait()
            # The caller logs into the trial's own logs folder; that must not block it.
            with (b / 'logs/seal.log').open('w'): org_trial_runner.cleanup(b, root / 'fes')
            self.assertEqual({p.name for p in b.iterdir()}, {'OWNER', 'logs', 'package-out', 'seal.result'})
            self.assertEqual((b / 'logs/kept/mister.jtcps1-abc/proof/signoff/golden_top.sta.summary').read_text(), 'slack')
            self.assertTrue((b / 'package-out/x/core.fcore').exists())
            self.assertIn('\nexpires: ', (b / 'OWNER').read_text())
            git('worktree', 'add', '-q', '--detach', str(b / 'wt-seal'))  # a retry can start again

    def test_preflight_fetches_pr_ref_and_rejects_moved_head(self):
        with tempfile.TemporaryDirectory() as d:
            b = Path(d) / 'build'; b.mkdir(); wt = b / 'wt-seal'; wt.mkdir()
            calls = []
            def run(*args, **kwargs):
                calls.append(args)
                if 'status' in args: return ''
                if 'show' in args: return 'core_id="mister.c64"'
                if 'refs/trial/pr^{commit}' in args: return HEAD
                if 'HEAD' in args: return FES
                return ''
            with patch.object(org_trial_runner, 'run', side_effect=run):
                plan = org_trial_runner.setup(Path(d), Path(d), b, FES, 'C64_MiSTer', '9', HEAD)
            self.assertEqual(plan['core_id'], 'mister.c64')
            self.assertTrue(any('+refs/pull/9/head:refs/trial/pr' in call for call in calls))
            with patch.object(org_trial_runner, 'run', side_effect=lambda *a, **k: 'c' * 40 if 'refs/trial/pr^{commit}' in a else run(*a, **k)):
                with self.assertRaisesRegex(ValueError, 'moved'): org_trial_runner.setup(Path(d), Path(d), b, FES, 'C64_MiSTer', '9', HEAD)

    def test_single_project_shared_fork_preflight_and_fail_closed(self):
        with tempfile.TemporaryDirectory() as d:
            b = Path(d) / 'build'; b.mkdir(); (b / 'wt-seal').mkdir()
            projects = ['mister.saturn']
            root_port = ''
            core_id = 'mister.saturn'

            def run(*args, **kwargs):
                if 'status' in args:
                    return ''
                if 'refs/trial/pr^{commit}' in args:
                    return HEAD
                if 'HEAD' in args:
                    return FES
                if 'show' in args and args[-1] == f'{HEAD}:fes/port.toml':
                    if not root_port:
                        raise RuntimeError('git failed: path fes/port.toml does not exist')
                    return root_port
                if 'ls-tree' in args and args[-1] == 'fes/port.toml':
                    return 'fes/port.toml' if root_port else ''
                if 'ls-tree' in args and args[-1] == f'{HEAD}:fes/ports':
                    return '\n'.join(projects)
                if 'ls-tree' in args and args[-1] == 'fes/ports':
                    return 'fes/ports' if projects else ''
                if 'show' in args and args[-1] == f'{HEAD}:fes/ports/mister.saturn/fes/port.toml':
                    return f'core_id = "{core_id}"\n'
                return ''

            with patch.object(org_trial_runner, 'run', side_effect=run):
                plan = org_trial_runner.setup(Path(d), Path(d), b, FES, 'Saturn_MiSTer', '1', HEAD)
                self.assertEqual(plan['core_id'], 'mister.saturn')
                self.assertNotIn('trial_head', plan)

                # Mismatched core_id fails closed.
                core_id = 'mister.other'
                with self.assertRaisesRegex(ValueError, 'core_id mismatch'):
                    org_trial_runner.setup(Path(d), Path(d), b, FES, 'Saturn_MiSTer', '1', HEAD)
                core_id = 'mister.saturn'

                # Multiple projects under fes/ports fail closed (non-jtcores).
                projects[:] = ['mister.saturn', 'mister.other']
                with self.assertRaisesRegex(ValueError, 'exactly one project'):
                    org_trial_runner.setup(Path(d), Path(d), b, FES, 'Saturn_MiSTer', '1', HEAD)
                projects[:] = ['mister.saturn']

                # Mixed root fes/port.toml and fes/ports fails closed.
                root_port = 'core_id = "mister.saturn"\n'
                with self.assertRaisesRegex(ValueError, 'mixed root'):
                    org_trial_runner.setup(Path(d), Path(d), b, FES, 'Saturn_MiSTer', '1', HEAD)

    def test_fit_invokes_producer_and_checks_timing_signoff_and_provenance(self):
        with tempfile.TemporaryDirectory() as d:
            b = Path(d); (b / 'logs').mkdir(); root = b / 'wt-seal/sources/misteross'; root.mkdir(parents=True)
            plan = {'repo': 'fes-system/C64_MiSTer', 'number': '9', 'head': HEAD, 'fes_head': FES, 'core_id': 'mister.c64'}
            producer = types.ModuleType('boards.de25nano.producers.build_mister_port_package')
            producer.mister_port = types.SimpleNamespace(fetch=lambda *a: None)
            def fake_producer():
                args = sys.argv
                self.assertEqual(args[args.index('--port-commit') + 1], HEAD)
                self.assertEqual(args[args.index('--port-core-id') + 1], 'mister.c64')
                self.assertEqual(producer.mister_port.fetch('https://github.com/fes-system/C64_MiSTer', HEAD, None), b / 'port.git')
                out = Path(args[args.index('--output') + 1]); out.mkdir(parents=True)
                (out / 'build-summary.json').write_text(json.dumps({'revision': FES, 'classification': 'trial-package-candidate', 'package_timing_admission': True}))
                (out / 'signoff-timing.json').write_text(json.dumps({'package_timing_admission': True, 'all_reported_timing_pass': True, 'unreviewed_failed_rules': 0}))
                pkg = Path(args[args.index('--package-output') + 1]) / 'core.fcore'
                body = f'[core]\nid="mister.c64"\n[source]\nrevision="{HEAD}"\nrepository="https://github.com/fes-system/C64_MiSTer"\n[build]\nrevision="{FES}"\n'.encode()
                with tarfile.open(pkg, 'w') as archive:
                    info = tarfile.TarInfo('manifest.toml'); info.size = len(body); archive.addfile(info, io.BytesIO(body))
            producer.main = fake_producer
            parents = {name: types.ModuleType(name) for name in ('boards', 'boards.de25nano', 'boards.de25nano.producers')}
            parents['boards.de25nano.producers'].build_mister_port_package = producer
            modules = {**parents, producer.__name__: producer}
            def fake_run(*args, **kwargs):
                if 'status' in args: return ''
                return HEAD if 'refs/trial/pr^{commit}' in args else FES
            with patch.dict(sys.modules, modules), patch.object(org_trial_runner, 'run', side_effect=fake_run), \
                 patch.dict(os.environ, {'QUARTUS_ROOTDIR': '/pro', 'SEAL_TOOLROOT': '/cache'}):
                org_trial_runner.fit(b, plan)
            result = json.loads((b / 'logs/org-trial-result.json').read_text())
            self.assertTrue(result['timing_admitted'] and result['signoff_admitted'])
            self.assertEqual(result['head'], HEAD)
            self.assertTrue((b / 'seal.result').read_text().startswith('DONE '))

    def test_upstream_sync_preflight_merges_with_fes_and_fails_closed(self):
        def git(repo, *args):
            return subprocess.check_output(
                ['git', '-C', str(repo), '-c', 'user.name=t', '-c', 'user.email=t@t', *args],
                text=True).strip()

        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            fes_repo = root / 'fes-repo'
            subprocess.run(['git', 'init', '-q', '-b', 'main', str(fes_repo)], check=True)
            (fes_repo / 'README.md').write_text('fes\n')
            git(fes_repo, 'add', '.')
            git(fes_repo, 'commit', '-q', '-m', 'init')
            fes_head = git(fes_repo, 'rev-parse', 'HEAD')
            fes_remote = root / 'fes-origin.git'
            subprocess.run(['git', 'clone', '--bare', '-q', str(fes_repo), str(fes_remote)], check=True)
            git(fes_repo, 'remote', 'add', 'origin', str(fes_remote))

            fork_work = root / 'fork-work'
            subprocess.run(['git', 'init', '-q', '-b', 'main', str(fork_work)], check=True)
            (fork_work / 'rtl').mkdir()
            (fork_work / 'rtl/cd_top.vhd').write_text('entity cd_top1 is end;\n')
            git(fork_work, 'add', '.')
            git(fork_work, 'commit', '-q', '-m', 'upstream1')
            up1 = git(fork_work, 'rev-parse', 'HEAD')

            git(fork_work, 'checkout', '-q', '-b', 'fes', up1)
            (fork_work / 'fes').mkdir()
            (fork_work / 'fes/port.toml').write_text('core_id = "mister.psx"\nmirror_branch = "main"\n')
            (fork_work / 'fes/licenses.json').write_text('{}\n')
            git(fork_work, 'add', '.')
            git(fork_work, 'commit', '-q', '-m', 'add fes metadata')

            git(fork_work, 'checkout', '-q', 'main')
            (fork_work / 'rtl/cd_top.vhd').write_text('entity cd_top2 is end;\n')
            git(fork_work, 'add', '.')
            git(fork_work, 'commit', '-q', '-m', 'upstream2')
            up2 = git(fork_work, 'rev-parse', 'HEAD')

            fork_remote = root / 'PSX_MiSTer.git'
            subprocess.run(['git', 'clone', '--bare', '-q', str(fork_work), str(fork_remote)], check=True)
            git(fork_remote, 'update-ref', 'refs/pull/18/head', up2)

            real_run = org_trial_runner.run
            def local_fetch(*args, **kwargs):
                rewritten = tuple(str(fork_remote) if a == 'https://github.com/fes-system/PSX_MiSTer' else a for a in args)
                return real_run(*rewritten, **kwargs)

            build = root / 'build-clean'; build.mkdir()
            with patch.object(org_trial_runner, 'run', side_effect=local_fetch):
                plan = org_trial_runner.setup(root, fes_repo, build, fes_head, 'PSX_MiSTer', '18', up2)
            self.assertEqual(plan['head'], up2)
            self.assertEqual(plan['core_id'], 'mister.psx')
            trial_head = plan['trial_head']
            self.assertRegex(trial_head, r'^[0-9a-f]{40}$')
            self.assertNotEqual(trial_head, up2)
            bare = build / 'port.git'
            self.assertIn('core_id = "mister.psx"', git(bare, 'show', f'{trial_head}:fes/port.toml'))
            self.assertIn('cd_top2', git(bare, 'show', f'{trial_head}:rtl/cd_top.vhd'))
            self.assertEqual(git(bare, 'merge-base', trial_head, 'refs/fork/main'), up2)

            # A PR branched from fes that deletes fes/port.toml still lacks metadata after merge -> fail closed.
            git(fork_work, 'checkout', '-q', '-b', 'delete-port', 'fes')
            git(fork_work, 'rm', '-q', 'fes/port.toml')
            git(fork_work, 'commit', '-q', '-m', 'delete port.toml')
            del_sha = git(fork_work, 'rev-parse', 'HEAD')
            git(fork_remote, 'fetch', '-q', str(fork_work), f'{del_sha}:refs/pull/19/head')
            build_del = root / 'build-del'; build_del.mkdir()
            with patch.object(org_trial_runner, 'run', side_effect=local_fetch):
                with self.assertRaises(RuntimeError):
                    org_trial_runner.setup(root, fes_repo, build_del, fes_head, 'PSX_MiSTer', '19', del_sha)

            # Conflicting changes between fes and upstream mirror fail closed.
            git(fork_work, 'checkout', '-q', 'fes')
            (fork_work / 'rtl/cd_top.vhd').write_text('entity cd_top_fes is end;\n')
            git(fork_work, 'add', '.')
            git(fork_work, 'commit', '-q', '-m', 'fes conflict')
            git(fork_remote, 'fetch', '-q', str(fork_work), 'fes:refs/heads/fes')
            build_conflict = root / 'build-conflict'; build_conflict.mkdir()
            with patch.object(org_trial_runner, 'run', side_effect=local_fetch):
                with self.assertRaises(RuntimeError):
                    org_trial_runner.setup(root, fes_repo, build_conflict, fes_head, 'PSX_MiSTer', '18', up2)

            # Missing fes base branch fails closed.
            git(fork_remote, 'update-ref', '-d', 'refs/heads/fes')
            build_nobase = root / 'build-nobase'; build_nobase.mkdir()
            with patch.object(org_trial_runner, 'run', side_effect=local_fetch):
                with self.assertRaises(RuntimeError):
                    org_trial_runner.setup(root, fes_repo, build_nobase, fes_head, 'PSX_MiSTer', '18', up2)

    def test_upstream_sync_fit_provenance_and_evidence_with_trial_head(self):
        merge_sha = '9' * 40
        with tempfile.TemporaryDirectory() as d:
            b = Path(d) / 'builds' / f'org-PSX_MiSTer-18-{FES[:8]}'
            (b / 'logs').mkdir(parents=True)
            root = b / 'wt-seal/sources/misteross'; root.mkdir(parents=True)
            plan = {'repo': 'fes-system/PSX_MiSTer', 'number': '18', 'head': HEAD,
                    'fes_head': FES, 'trial_head': merge_sha, 'core_id': 'mister.psx'}
            (b / 'org-trial-plan.json').write_text(json.dumps(plan))
            producer = types.ModuleType('boards.de25nano.producers.build_mister_port_package')
            producer.mister_port = types.SimpleNamespace(fetch=lambda *a: None)
            def fake_producer():
                args = sys.argv
                self.assertEqual(args[args.index('--port-commit') + 1], merge_sha)
                self.assertEqual(producer.mister_port.fetch('https://github.com/fes-system/PSX_MiSTer', merge_sha, None), b / 'port.git')
                with self.assertRaises(ValueError):
                    producer.mister_port.fetch('https://github.com/fes-system/PSX_MiSTer', HEAD, None)
                out = Path(args[args.index('--output') + 1]); out.mkdir(parents=True)
                (out / 'build-summary.json').write_text(json.dumps({'revision': FES, 'classification': 'trial-package-candidate', 'package_timing_admission': True}))
                (out / 'signoff-timing.json').write_text(json.dumps({'package_timing_admission': True, 'all_reported_timing_pass': True, 'unreviewed_failed_rules': 0}))
                pkg = Path(args[args.index('--package-output') + 1]) / 'core.fcore'
                body = f'[core]\nid="mister.psx"\n[source]\nrevision="{merge_sha}"\nrepository="https://github.com/fes-system/PSX_MiSTer"\n[build]\nrevision="{FES}"\n'.encode()
                with tarfile.open(pkg, 'w') as archive:
                    info = tarfile.TarInfo('manifest.toml'); info.size = len(body); archive.addfile(info, io.BytesIO(body))
            producer.main = fake_producer
            parents = {name: types.ModuleType(name) for name in ('boards', 'boards.de25nano', 'boards.de25nano.producers')}
            parents['boards.de25nano.producers'].build_mister_port_package = producer
            modules = {**parents, producer.__name__: producer}
            def fake_run(*args, **kwargs):
                if 'status' in args: return ''
                if 'refs/trial/pr^{commit}' in args: return HEAD
                if 'refs/trial/merge^{commit}' in args: return merge_sha
                return FES
            with patch.dict(sys.modules, modules), patch.object(org_trial_runner, 'run', side_effect=fake_run), \
                 patch.dict(os.environ, {'SEAL_Q': d, 'SEAL_R': d, 'DE25_SEAL_PHASE': 'fit',
                                         'QUARTUS_ROOTDIR': '/pro', 'SEAL_TOOLROOT': '/cache'}), \
                 patch.object(sys, 'argv', ['runner', 'org-PSX_MiSTer-18', FES, f'de25:org-PSX_MiSTer-18@{HEAD}', 'core']):
                org_trial_runner.main()

            result = json.loads((b / 'logs/org-trial-result.json').read_text())
            self.assertEqual(result['head'], HEAD)
            self.assertEqual(result['trial_head'], merge_sha)
            entry = {'repo': 'fes-system/PSX_MiSTer', 'number': 18, 'head': HEAD, 'fes_head': FES,
                     'state': 'RUNNING', 'unit': 'u', 'build_dir': str(b)}
            org_hilq.collect({'prs': {'fes-system/PSX_MiSTer#18': entry}}, lambda u: False)
            self.assertEqual(entry['state'], 'PASS')
            self.assertEqual(entry['evidence']['head'], HEAD)
            self.assertEqual(entry['evidence']['trial_head'], merge_sha)

            # Reject bad/missing trial_head or head mismatch against manifest source.revision.
            for bad in ({**result, 'trial_head': HEAD}, {**result, 'trial_head': 'bad'},
                        {**result, 'head': merge_sha}, {k: v for k, v in result.items() if k != 'trial_head'}):
                (b / 'logs/org-trial-result.json').write_text(json.dumps(bad))
                entry['state'] = 'RUNNING'
                org_hilq.collect({'prs': {'fes-system/PSX_MiSTer#18': entry}}, lambda u: False)
                self.assertEqual(entry['state'], 'FAIL')

    def test_jtcores_upstream_sync_trial_head_preflight_and_evidence(self):
        merge_sha = '8' * 40
        def run(*args, **kwargs):
            if 'HEAD' in args: return FES
            if 'refs/trial/pr^{commit}' in args: return HEAD
            if 'refs/fork/fes^{commit}' in args: return FES
            if 'refs/trial/merge^{commit}' in args: return merge_sha
            if 'merge-tree' in args: return '7' * 40
            if 'commit-tree' in args: return merge_sha
            if 'ls-tree' in args:
                if args[-1] == 'fes/ports':
                    return '' if HEAD in args else '\n'.join(JT_CORES)
                if args[-1] == 'fes/port.toml':
                    return ''
                if args[-1] == f'{HEAD}:fes/ports':
                    raise RuntimeError('fatal: Not a valid object name')
                if args[-1] == f'{merge_sha}:fes/ports':
                    return '\n'.join(JT_CORES)
            if 'show' in args and args[-1].startswith(f'{merge_sha}:fes/ports/'):
                core = args[-1].split('/')[2]
                return f'core_id="{core}"'
            return ''

        with tempfile.TemporaryDirectory() as d, patch.object(org_trial_runner, 'run', side_effect=run), \
             patch.object(org_trial_runner, 'check_jtcores') as check, \
             patch.dict(os.environ, {'SEAL_Q': d, 'SEAL_R': d, 'DE25_SEAL_PHASE': 'preflight'}), \
             patch.object(sys, 'argv', ['runner', 'org-jtcores-7', FES, f'de25:org-jtcores-7@{HEAD}', 'core']):
            b = Path(d) / 'builds' / f'org-jtcores-7-{FES[:8]}'
            org_trial_runner.main()
            expected_plan = {**jt_plan(), 'number': '7', 'trial_head': merge_sha}
            check.assert_called_once_with(b, expected_plan)
            self.assertEqual(json.loads((b / 'org-trial-plan.json').read_text()), expected_plan)

        with tempfile.TemporaryDirectory() as d:
            b = Path(d); (b / 'logs').mkdir()
            one, two = [{'core_id': core, 'head': HEAD, 'trial_head': merge_sha, 'fes_head': FES,
                         'upstream_commit': 'c' * 40, 'licenses_sha256': str(i) * 64, 'timing': jt_timing()}
                        for i, core in enumerate(JT_CORES)]
            receipt = {**jt_plan(), 'number': '7', 'trial_head': merge_sha, 'trials': [one, two]}
            proof = b / 'trials.json'; proof.write_text(json.dumps(receipt))
            sha = hashlib.sha256(proof.read_bytes()).hexdigest()
            (b / 'seal.result').write_text(f'DONE {proof} {sha} fes.org-trial\n')
            entry = {'repo': 'fes-system/jtcores', 'number': 7, 'head': HEAD, 'fes_head': FES,
                     'core_ids': list(JT_CORES), 'state': 'RUNNING', 'unit': 'u', 'build_dir': str(b)}
            org_hilq.collect({'prs': {'fes-system/jtcores#7': entry}}, lambda u: False)
            self.assertEqual(entry['state'], 'PASS')
            self.assertEqual(entry['evidence']['trial_head'], merge_sha)

            bad = {**receipt, 'trials': [one, {k: v for k, v in two.items() if k != 'trial_head'}]}
            proof.write_text(json.dumps(bad))
            sha = hashlib.sha256(proof.read_bytes()).hexdigest()
            (b / 'seal.result').write_text(f'DONE {proof} {sha} fes.org-trial\n')
            entry['state'] = 'RUNNING'
            org_hilq.collect({'prs': {'fes-system/jtcores#7': entry}}, lambda u: False)
            self.assertEqual(entry['state'], 'FAIL')


if __name__ == '__main__': unittest.main()
