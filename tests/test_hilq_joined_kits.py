"""Which DE25 kit the queue gives a job, with kits that joined the pool by themselves."""
import importlib.util
import json
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / 'scripts/powerboat'
J8G, CBL, NEW, OTHER = 'TRWU8J8G', 'TRWU8CBL', 'NET000461', 'NET000462'


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def load_hilq(home):
    """hilq.py with stand-ins for the helpers that are only on the kit host."""
    stubs = {
        'hil_paths': types.SimpleNamespace(software_path=None, abi_path=None, IGNORED=()),
        'org_hilq': types.ModuleType('org_hilq'),
        'hil_pc386': types.ModuleType('hil_pc386'),
        'baseline': types.SimpleNamespace(hstate=lambda name: Path(home) / name),
    }
    for name in ('de25_hilq', 'de25_pool'):
        stubs[name] = load(name, SCRIPTS / f'{name}.py')
    with mock.patch.dict(sys.modules, stubs), mock.patch.dict(os.environ, {'HILQ_HOME': home, 'HOME': home}):
        return load('hilq', SCRIPTS / 'hilq.py'), stubs['de25_pool']


class JoinedKitDispatchTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)
        self.hilq, pool = load_hilq(self.tmp.name)
        self.boards = {serial: pool._build_board(serial, self.home, self.home, self.home, joined=serial in (NEW, OTHER))
                       for serial in (CBL, NEW, OTHER, J8G)}
        self.keep_out = mock.Mock(return_value='')
        for name, value in (('DE25_BOARDS', self.boards), ('de25_keep_out', self.keep_out)):
            patch = mock.patch.object(self.hilq, name, value)
            patch.start()
            self.addCleanup(patch.stop)

    def ran(self, *labels):
        """The kits' last runs, oldest first."""
        for hour, label in enumerate(labels):
            (self.home / 'runs' / f'1-0123abcd-{label}-20261224-{hour:02d}0000').mkdir(parents=True)

    def choose(self, mode, *free):
        return self.hilq.de25_choice(mode, free, J8G)

    def test_joined_kit_and_cbl_take_turns(self):
        self.ran('CBL', '461', '462')
        for mode in ('network', 'none'):
            self.assertEqual(self.choose(mode, J8G, CBL, NEW, OTHER), CBL)
        (self.home / 'runs/2-0123abcd-CBL-20261224-090000').mkdir()
        self.assertEqual(self.choose('network', J8G, CBL, NEW, OTHER), NEW)

    def test_kit_without_a_run_goes_first(self):
        self.ran('CBL', '462')
        self.assertEqual(self.choose('network', J8G, CBL, NEW, OTHER), NEW)

    def test_hdmi_job_only_gets_the_capture_kit(self):
        self.assertEqual(self.choose('hdmi', J8G, CBL, NEW), J8G)
        self.assertIsNone(self.choose('hdmi', CBL, NEW))

    def test_unset_video_defaults_to_network(self):
        self.ran('CBL', '461')
        self.assertEqual(self.choose(None, J8G, CBL, NEW), CBL)
        self.assertEqual(self.choose(None, CBL, NEW), CBL)
        self.assertEqual(self.choose(None, J8G), J8G)

    def test_capture_kit_is_the_last_resort_for_other_jobs(self):
        self.ran('J8G', 'CBL', '461')
        self.assertEqual(self.choose('network', J8G, NEW), NEW)
        self.assertEqual(self.choose('network', J8G), J8G)

    def test_kit_that_takes_no_jobs_is_passed_over(self):
        self.ran('461', 'CBL')
        self.keep_out.side_effect = lambda board: '' if board['short'] == 'CBL' else 'its Menu is not up'
        self.assertEqual(self.choose('network', J8G, CBL, NEW), CBL)
        self.assertIsNone(self.choose('network', NEW))
        self.assertIsNone(self.choose('hdmi', J8G))

    def test_untied_run_counts_for_the_kit_it_got(self):
        self.ran('CBL', '461')
        run = self.home / 'runs/2-0123abcd-POOL-20261224-090000'
        run.mkdir()
        self.assertEqual(self.choose('network', CBL, NEW), CBL)
        (run / 'claimed-kit').write_text('CBL\n')
        self.assertEqual(self.choose('network', CBL, NEW), NEW)

    def test_untied_run_records_its_kit_and_baseline(self):
        run = self.home / 'run'
        run.mkdir()
        entry = {'kit': 'POOL', 'run_dir': str(run), 'baseline': None, 'baseline_id': 'unrecorded'}
        self.hilq.settle_kit(entry)
        self.assertEqual(entry['kit'], 'POOL')
        (run / 'baseline.json').write_text('{"bundle": "x"}')
        for token, label in (('D25', 'J8G'), ('CBL', 'CBL'), ('461', '461')):
            entry['kit'] = 'POOL'
            (run / 'claimed-kit').write_text(token + '\n')
            self.hilq.settle_kit(entry)
            self.assertEqual((entry['kit'], entry['baseline']), (label, {'bundle': 'x'}))
            self.assertEqual(entry['baseline_id'], self.hilq.baseline_id({'bundle': 'x'}))

    def test_runner_entry(self):
        self.assertEqual(self.hilq.de25_run(NEW), {'label': '461', 'kit_arg': '461', 'runner': 'hil-de25-core.sh'})
        self.assertEqual(self.hilq.de25_run(J8G)['kit_arg'], 'D25')
        self.assertIsNone(self.hilq.de25_run('TRWU8XYZ'))


class JobToolTests(unittest.TestCase):
    def test_core_test_uses_the_tool_built_with_its_software(self):
        with tempfile.TemporaryDirectory() as home:
            hilq, _ = load_hilq(home)
        baseline = {'built_image_release': '/q/builds/baseline-1/wt/out/appliance/releases/abc'}
        for kind, tool in (('core+sw', '/q/builds/7-0123abcd/bin/fogcast'), ('core', '/q/builds/baseline-1/bin/fogcast')):
            entry = {'kind': kind, 'build_dir': '/q/builds/7-0123abcd'}
            self.assertEqual(hilq.job_fogcast(entry, baseline), tool)


class PoolAdapterTests(unittest.TestCase):
    def call(self, kit, label):
        adapter = load('hilq_de25_pool', SCRIPTS / 'hilq-de25-pool.py')
        argv = ['hilq-de25-pool.py', '--kit', kit, '--needs-video', 'network', label, '1', 'f' * 40, '/build', '/run']
        with mock.patch.object(sys, 'argv', argv), mock.patch.object(adapter, 'run', return_value=0) as run, \
                mock.patch('sys.stderr'):
            adapter.main()
        return run.call_args.args

    def test_kits_and_their_runner_labels(self):
        for kit, label in (('J8G', 'D25'), ('CBL', 'CBL'), ('461', '461'), ('POOL', 'POOL')):
            self.assertEqual(self.call(kit, label)[2:5], (kit, 'network', label))

    def test_default_video_reaches_the_pool_as_network(self):
        adapter = load('hilq_de25_pool', SCRIPTS / 'hilq-de25-pool.py')
        with tempfile.TemporaryDirectory() as tmp:
            argv = ['hilq-de25-pool.py', '--kit', '461', '--needs-video', 'default', '461', '1', 'f' * 40, '/build', tmp]
            with mock.patch.object(sys, 'argv', argv), mock.patch.object(adapter.subprocess, 'run') as run:
                run.return_value.returncode = 0
                adapter.main()
        command = run.call_args.args[0]
        self.assertEqual(command[command.index('--needs-video') + 1], 'network')

    def test_no_video_job_reaches_the_pool_in_its_own_word(self):
        adapter = load('hilq_de25_pool', SCRIPTS / 'hilq-de25-pool.py')
        with tempfile.TemporaryDirectory() as tmp:
            argv = ['hilq-de25-pool.py', '--kit', '461', '--needs-video', 'none', '461', '1', 'f' * 40, '/build', tmp]
            with mock.patch.object(sys, 'argv', argv), mock.patch.object(adapter.subprocess, 'run') as run:
                run.return_value.returncode = 0
                adapter.main()
        command = run.call_args.args[0]
        self.assertEqual(command[command.index('--needs-video') + 1], 'no')

    def test_untied_job_names_no_kit_and_takes_joined_ones(self):
        adapter = load('hilq_de25_pool', SCRIPTS / 'hilq-de25-pool.py')
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(adapter.subprocess, 'run') as run:
            run.return_value.returncode = 0
            adapter.run('pool', 'watch', 'POOL', 'network', 'POOL', '1', 'f' * 40, '/build', tmp)
        command = run.call_args.args[0]
        self.assertNotIn('--kit', command)
        self.assertLess(command.index('--joined-kits'), command.index('--run'))

    def test_untied_job_keeps_the_baseline_of_its_kit(self):
        adapter = load('hilq_de25_pool', SCRIPTS / 'hilq-de25-pool.py')
        with tempfile.TemporaryDirectory() as tmp:
            baseline = Path(tmp, 'CBL.json')
            baseline.write_text('{"bundle": "x"}')
            run_dir = Path(tmp, 'run')
            run_dir.mkdir()
            argv = ['hilq-de25-pool.py', '--claimed', 'true', 'POOL', '1', 'f' * 40, '/build', str(run_dir)]
            with mock.patch.object(sys, 'argv', argv), \
                    mock.patch.dict(os.environ, {'DE25_RESTORE_BASELINE': str(baseline)}):
                self.assertEqual(adapter.main(), 0)
            self.assertEqual((run_dir / 'baseline.json').read_text(), baseline.read_text())

    def test_wrong_label_is_refused(self):
        for kit, label in (('J8G', 'J8G'), ('461', 'CBL'), ('CBL', 'D25'), ('POOL', 'D25'), ('461', 'POOL'), ('../x', '../x')):
            with self.assertRaises(SystemExit):
                self.call(kit, label)


class EffectiveVideoModeTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)
        self.hilq, _ = load_hilq(self.tmp.name)
        self.build = self.home / 'build'
        self.build.mkdir()

    def entry(self, **kwargs):
        data = {'kind': 'de25-core', 'kit_target': 'D25', 'build_dir': str(self.build)}
        data.update(kwargs)
        return data

    def write_plan(self, *cores):
        jobs = [{'package_core_id': core} for core in cores]
        (self.build / 'de25-plan.json').write_text(json.dumps({'jobs': jobs}))

    def write_network_head(self, *, native_audio=False):
        wt = self.build / 'wt-seal'
        (wt / 'scripts/powerboat').mkdir(parents=True, exist_ok=True)
        (wt / 'sources/FogCast/internal/httpapi').mkdir(parents=True, exist_ok=True)
        (wt / 'scripts/powerboat/hil-de25-core.sh').write_text('DE25_VIDEO_MODE=network\n')
        (wt / 'sources/FogCast/internal/httpapi/display_frame.go').write_text('package httpapi\n')
        if native_audio:
            (wt / 'scripts').mkdir(exist_ok=True)
            (wt / 'scripts/de25_pc386_smoke.py').write_text('NATIVE_AUDIO_MIN_RMS = 1\naudio_source = 1\n')

    def test_unspecified_job_defaults_to_network_when_the_head_can_capture(self):
        self.write_plan('fes.pong')
        self.write_network_head()
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'network')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(kind='kit-sw')), 'network')

    def test_explicit_hdmi_and_none_keep_their_modes(self):
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video=True)), 'hdmi')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video='yes')), 'hdmi')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video='hdmi')), 'hdmi')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video=False)), 'none')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video='no')), 'none')
        self.assertEqual(self.hilq.effective_video_mode(self.entry(needs_video='network')), 'network')

    def test_forced_hdmi_cores_and_missing_network_support_fall_back_to_hdmi(self):
        self.write_plan('fes.ramtest')
        self.write_network_head()
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'hdmi')

        self.write_plan('fes.pong')
        (self.build / 'wt-seal' / 'scripts/powerboat/hil-de25-core.sh').unlink()
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'hdmi')

        (self.build / 'de25-plan.json').unlink()
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'hdmi')

    def test_native_audio_cores_need_exact_head_support(self):
        self.write_plan('fes.pc386')
        self.write_network_head()
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'hdmi')
        self.write_network_head(native_audio=True)
        self.assertEqual(self.hilq.effective_video_mode(self.entry()), 'network')

    def test_fesos_stays_without_hdmi_capture(self):
        self.assertEqual(self.hilq.effective_video_mode(self.entry(kind='de25-fesos')), 'none')


if __name__ == '__main__':
    unittest.main()
