import dataclasses
import importlib.util
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

from scripts import de25_seal_plan as sp, recipes
from tests import family_recipes

ROOT = Path(__file__).resolve().parents[1]


def setUpModule():
    """Plan a tree that a family repository is assembled into."""
    load = recipes.load_recipes

    def assembled(*path, board, **options):
        found = load(*path, board=board, **options)
        return found if path else {**found, **family_recipes.rows(recipes, board)}
    patcher = mock.patch.object(sp, 'load_recipes', assembled)
    patcher.start()
    unittest.addModuleCleanup(patcher.stop)


def ids(design='d', toolchain='t', firmware_generator=None):
    result = {'design': design, 'toolchain': toolchain}
    if firmware_generator is not None:
        result['firmware_generator'] = firmware_generator
    return result


def probed(**models):
    """core_id -> {model: identities}; model None means a single-package producer."""
    result = {}
    for core_id, by_model in models.items():
        result[core_id] = {'models': list(by_model), 'error': None,
                           'identities': {(m or ''): v for m, v in by_model.items()}}
    return result


class RegistryTests(unittest.TestCase):
    def test_registered_recipes_are_de25_quartus_pro_producers(self):
        recipes = sp.registered()
        self.assertIn('fes.menu', recipes)
        self.assertIn('fes.pc386', recipes)
        for recipe in recipes.values():
            self.assertTrue(recipe.producer_script.startswith('boards/de25nano/producers/'))

    def test_pc386_recipe_uses_machine_tool_set_and_sealer_hooks(self):
        recipes = sp.registered()
        self.assertEqual(recipes['fes.pc386'].front_end, 'yosys')
        self.assertEqual(sp.parse_selection('fes.pc386', recipes), [('fes.pc386', None)])
        self.assertIn('module.MACHINE.tool_set', sp.PROBE)
        sealer = (ROOT / 'scripts/powerboat/de25-seal-auto.sh').read_text()
        self.assertIn('build_pc386_firmware.py', sealer)
        self.assertIn('FES_HOST_ROOT=${FES_HOST_ROOT:-$HOME}', sealer)
        producer_loop = sealer.index('while IFS=$', sealer.index('RESULTS=()'))
        self.assertLess(sealer.index('cores/fes-pc386/firmware/fes_at/build.py --rom'), producer_loop)
        self.assertLess(sealer.index('scripts/build_pc386_firmware.py --download'), producer_loop)
        self.assertIn('ROUTER=${FES_GPU_ROUTER:-OFF}', sealer)
        self.assertIn('if [ "$CORE" = fes.pc386 ] || [ "$CORE" = fes.pcp5 ]; then', sealer)
        self.assertNotIn('ROUTER=HIP', sealer)
        self.assertNotIn('command -v nvcc', sealer)

    def test_pcp5_recipe_is_one_package_named_by_its_core(self):
        # The pcp5 smoke requires the slug fes.pcp5, and the seed of the reviewed bring-up fit.
        recipes = sp.registered()
        self.assertEqual(recipes['fes.pcp5'].front_end, 'yosys')
        self.assertEqual(recipes['fes.pcp5'].quartus['seeds'], [2])
        self.assertEqual(sp.parse_selection('fes.pcp5', recipes), [('fes.pcp5', None)])
        self.assertEqual(sp.slug('fes.pcp5', None), 'fes.pcp5')

    def test_a_non_pro_recipe_is_refused(self):
        recipe = sp.registered()['fes.menu']
        for bad in (
                dataclasses.replace(recipe, quartus=dict(recipe.quartus, edition='lite')),
                dataclasses.replace(recipe, front_end='quartus-lite')):
            original = sp.load_recipes
            sp.load_recipes = lambda *a, **k: {'fes.menu': bad}
            try:
                with self.assertRaisesRegex(sp.PlanError, 'not a DE25 Quartus Pro'):
                    sp.registered()
            finally:
                sp.load_recipes = original

    def test_an_empty_base_registry_is_allowed_for_auto_comparison(self):
        with mock.patch.object(sp, 'load_recipes', return_value={}):
            self.assertEqual(sp.registered(Path('base/core-recipes.toml'), allow_empty=True), {})
            with self.assertRaisesRegex(sp.PlanError, 'no registered DE25 recipes'):
                sp.registered(Path('base/core-recipes.toml'))


class SelectionTests(unittest.TestCase):
    def setUp(self):
        # fes.example stands for any multi-model machine; the plan only sees its models.
        self.recipes = dict(sp.registered())
        self.recipes['fes.example'] = dataclasses.replace(self.recipes['fes.menu'], core_id='fes.example')

    def test_parse(self):
        self.assertIsNone(sp.parse_selection('auto', self.recipes))
        self.assertEqual(sp.parse_selection('fes.example@128,fes.menu', self.recipes),
                         [('fes.example', '128'), ('fes.menu', None)])
        self.assertEqual({core for core, _ in sp.parse_selection('all', self.recipes)}, set(self.recipes))
        for bad in ('', 'fes.pong', 'build_menu_package.py', 'fes.menu@', 'fes.menu,fes.menu', '../x'):
            with self.assertRaises(sp.PlanError, msg=bad):
                sp.parse_selection(bad, self.recipes)

    def test_auto_selects_only_moved_models(self):
        base = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids()},
                         'fes.example': {'48': ids('a'), '128': ids('b')}, 'fes.pcxt-dos': {'xt': ids()}})
        head = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids(toolchain='t2')},
                         'fes.example': {'48': ids('a2'), '128': ids('b'), 'plus3': ids('c')},
                         'fes.pcxt-dos': {'xt': ids()}})
        recipes = {k: self.recipes[k] for k in head}
        jobs = sp.plan(recipes, head, None, base)
        self.assertEqual([(j['slug'], j['reason']) for j in jobs], [
            ('fes.ramtest', 'toolchain selection changed'),
            ('fes.example-48', 'design identity changed'),
            ('fes.example-plus3', 'new or undescribed at the merge base')])
        self.assertEqual(jobs[1]['model'], '48')
        self.assertIsNone(jobs[0]['model'])

    def test_a_recipe_the_base_cannot_describe_is_built(self):
        head = probed(**{'fes.menu': {None: ids()}, 'fes.pcxt-dos': {'xt': ids()}})
        base = probed(**{'fes.menu': {None: ids()}})
        base['fes.pcxt-dos'] = {'models': None, 'identities': {}, 'error': 'LookupError: missing'}
        recipes = {k: self.recipes[k] for k in head}
        self.assertEqual([j['slug'] for j in sp.plan(recipes, head, None, base)], ['fes.pcxt-dos-xt'])

    def test_no_moved_input_falls_back_to_menu(self):
        head = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids()}})
        recipes = {k: self.recipes[k] for k in head}
        jobs = sp.plan(recipes, head, None, head)
        self.assertEqual([j['slug'] for j in jobs], ['fes.menu'])

    def test_auto_selects_firmware_generator_drift(self):
        self.assertIn('firmware-generator', sp.PROBE)
        base = probed(**{'fes.menu': {None: ids()}, 'fes.pc386': {'486sx': ids(firmware_generator='f1'),
                                                                   '486dx': ids(firmware_generator='f1')}})
        head = probed(**{'fes.menu': {None: ids()}, 'fes.pc386': {'486sx': ids(firmware_generator='f2'),
                                                                   '486dx': ids(firmware_generator='f2')}})
        recipes = {k: self.recipes[k] for k in head}
        jobs = sp.plan(recipes, head, None, base)
        self.assertEqual([(j['slug'], j['reason']) for j in jobs], [
            ('fes.pc386-486sx', 'firmware generator changed'),
            ('fes.pc386-486dx', 'firmware generator changed')])

    def test_a_broken_head_producer_fails_closed(self):
        head = probed(**{'fes.menu': {None: ids()}})
        head['fes.ramtest'] = {'models': None, 'identities': {}, 'error': 'BuildError: boom'}
        recipes = {k: self.recipes[k] for k in head}
        with self.assertRaisesRegex(sp.PlanError, 'cannot describe this head'):
            sp.plan(recipes, head, None, head)

    def test_explicit_selection_builds_every_model_or_the_named_one(self):
        head = probed(**{'fes.example': {'48': ids(), '128': ids()}, 'fes.menu': {None: ids()}})
        recipes = {k: self.recipes[k] for k in head}
        self.assertEqual([j['slug'] for j in sp.plan(recipes, head, [('fes.example', None)])],
                         ['fes.example-48', 'fes.example-128'])
        self.assertEqual([j['slug'] for j in sp.plan(recipes, head, [('fes.example', '128')])],
                         ['fes.example-128'])
        with self.assertRaisesRegex(sp.PlanError, 'has no model pentagon'):
            sp.plan(recipes, head, [('fes.example', 'pentagon')])

    def test_plan_carries_the_per_model_package_core_id(self):
        head = probed(**{'fes.ramtest': {None: ids()},
                         'fes.example': {'48': ids(), '128': ids()}, 'fes.menu': {None: ids()}})
        head['fes.example']['package_core_ids'] = {'48': 'fes.example', '128': 'fes.example128'}
        recipes = {k: self.recipes[k] for k in head}
        jobs = sp.plan(recipes, head, [('fes.ramtest', None), ('fes.example', '128'), ('fes.menu', None)])
        self.assertEqual([(j['slug'], j['core_id'], j['package_core_id']) for j in jobs], [
            ('fes.ramtest', 'fes.ramtest', 'fes.ramtest'),
            ('fes.example-128', 'fes.example', 'fes.example128'),
            ('fes.menu', 'fes.menu', 'fes.menu')])

    def test_package_core_id_follows_producer_mappings(self):
        producer_check = '''
import json
import sys

sys.path.insert(0, sys.argv[1])
from boards.de25nano.producers import build_ramtest_package as ramtest
from boards.de25nano.producers import build_menu_package as menu
from scripts import de25_seal_plan as sp

print(json.dumps([
    sp.package_core_id(ramtest, 'fes.ramtest', None),
    sp.package_core_id(menu, 'fes.menu', None),
]))
'''
        result = subprocess.run(
            [sys.executable, '-c', producer_check, str(ROOT / 'sources/misteross')],
            cwd=ROOT, capture_output=True, text=True, check=True, timeout=30)
        self.assertEqual(json.loads(result.stdout), [
            'fes.ramtest', 'fes.menu'])

    def test_auto_requires_a_base(self):
        head = probed(**{'fes.menu': {None: ids()}})
        with self.assertRaisesRegex(sp.PlanError, 'merge-base'):
            sp.plan({'fes.menu': self.recipes['fes.menu']}, head, None, None)

    def test_auto_uses_the_base_registry_when_a_producer_already_exists(self):
        head_recipes = {core_id: self.recipes[core_id] for core_id in ('fes.menu', 'fes.ramtest')}
        base_recipes = {'fes.menu': self.recipes['fes.menu']}
        same_identities = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids()}})

        with tempfile.TemporaryDirectory() as directory:
            base_root = Path(directory) / 'base'
            output_dir = Path(directory) / 'out'
            base_registry = base_root / 'config/core-recipes.toml'
            base_registry.parent.mkdir(parents=True)
            base_registry.write_text('base recipe registry fixture\n')
            # Model an existing producer file that was not registered at the base.
            base_producer = base_root / 'sources/misteross' / self.recipes['fes.ramtest'].producer_script
            base_producer.parent.mkdir(parents=True)
            base_producer.write_text('# producer already exists at base\n')

            def registry_for(path=None, *, allow_empty=False):
                if path is None:
                    return head_recipes
                self.assertEqual(Path(path), base_registry)
                self.assertTrue(allow_empty)
                return base_recipes

            def probe_checkout(root, recipes):
                if Path(root) == ROOT:
                    return same_identities
                self.assertEqual(Path(root), base_root)
                self.assertTrue(base_producer.is_file())
                # The registered recipes constrain the base probe even when a
                # matching producer source happens to be present there.
                return {core_id: same_identities[core_id] for core_id in recipes}

            with mock.patch.object(sp, 'registered', side_effect=registry_for), \
                    mock.patch.object(sp, 'probe', side_effect=probe_checkout):
                sp.main(['--select', 'auto', '--base-root', str(base_root), '--output-dir', str(output_dir)])

            plan_record = json.loads((output_dir / 'de25-plan.json').read_text())
            self.assertEqual(
                [(job['core_id'], job['reason']) for job in plan_record['jobs']],
                [('fes.ramtest', 'new or undescribed at the merge base')])
            self.assertEqual(set(plan_record['base']), {'fes.menu'})


class PowerboatScriptTests(unittest.TestCase):
    def setUp(self):
        self.dir = ROOT / 'scripts/powerboat'

    def test_sealer_takes_its_jobs_from_the_exact_head_plan(self):
        sealer = (self.dir / 'de25-seal-auto.sh').read_text()
        self.assertIn('"$W/scripts/de25_seal_plan.py"', sealer)
        self.assertNotIn('build_menu_package.py', sealer)
        self.assertIn('build-summary.json', sealer)
        self.assertIn('git -C "$R" merge-base', sealer)
        self.assertIn('def pr_selection', sealer)
        self.assertIn('--paths-file', sealer)
        self.assertIn('--queue-entry', sealer)
        self.assertIn('not re-arming', sealer)
        self.assertIn('DE25 PR SEAL SCOPE CAPPED', sealer)
        self.assertIn('[ "$SELECT" = full ]', sealer)

    def test_sealer_admits_the_planned_per_model_core_id(self):
        sealer = (self.dir / 'de25-seal-auto.sh').read_text()
        self.assertIn('read -r SLUG SRC MODEL CORE PACKAGE_CORE', sealer)
        self.assertIn('"$OUT/manifest.toml"', sealer)
        self.assertIn("summary.get('core_id') == package_core", sealer)
        self.assertIn("exported manifest core id differs from plan", sealer)
        self.assertIn("exported package core id differs from plan", sealer)
        self.assertNotIn('[ -n "${PACKAGE_CORE:-}" ]', sealer)
        self.assertIn('MODEL_CORE_IDS', sp.PROBE)
        self.assertIn('core_id_for', sp.PROBE)
        self.assertIn('package_core_ids', sp.PROBE)

        fn_start = sealer.index('valid_plan_row() {')
        fn_end = sealer.index('\n}\n', fn_start) + 3
        valid_plan_row_fn = sealer[fn_start:fn_end]
        with tempfile.TemporaryDirectory() as directory:
            src_root = Path(directory)
            producer = src_root / 'boards/de25nano/producers/build_menu_package.py'
            producer.parent.mkdir(parents=True)
            producer.write_text('# stub\n')

            def check_row(row):
                script = valid_plan_row_fn + f'''
IFS=$'\\t' read -r SLUG SRC MODEL CORE PACKAGE_CORE <<< {shlex.quote(row)}
if valid_plan_row {shlex.quote(str(src_root))}; then echo OK; else echo REJECT; fi
'''
                return subprocess.check_output(['bash', '-c', script], text=True).strip()

            self.assertEqual(check_row('fes.menu\tboards/de25nano/producers/build_menu_package.py\t-\tfes.menu\tfes.menu'), 'OK')
            self.assertEqual(check_row('fes.menu\tboards/de25nano/producers/build_menu_package.py\t-\tfes.menu'), 'REJECT')
            self.assertEqual(check_row('fes.menu\tboards/de25nano/producers/build_menu_package.py\t-\tfes.menu\tbad_core'), 'REJECT')

    def test_remote_sealer_requires_quartus_jobs_without_flock_fallback(self):
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        self.assertNotIn('flock', remote)
        self.assertNotIn('LOCK_3090', remote)
        self.assertNotIn('LOCK_POWERBOAT', remote)
        fn_start = remote.index('acquire_and_fit(){')
        fn_end = remote.index('\nhas_license_119013(){', fn_start)
        acquire_fn = remote[fn_start:fn_end]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            b_dir = root / 'builds/1-aaaaaaaa'
            (b_dir / 'wt-seal/sources/misteross/scripts').mkdir(parents=True)
            (b_dir / 'job-record.json').write_text('{"probes": [], "producers": []}\n')
            script = acquire_fn + f'''
HOST=fes-build-3090
is_remote(){{ [[ "$1" != powerboat ]]; }}
remote_toolroot(){{ echo "$RW/toolchains"; }}
PR=1
H={'a' * 40}
SELECTION=de25:pr
K=core
Q={json.dumps(str(root))}
B={json.dumps(str(b_dir))}
RW={json.dumps(str(root / 'remote'))}
RB={json.dumps(str(root / 'remote/builds/1-aaaaaaaa'))}
QUARTUS_PRO=/opt/quartus
VENDOR=/opt/vendor.zip
SEAL_CAP=60
WAIT_CAP=60
REMOTE_REPO=/opt/remote-repo
LOCAL_REPO=/opt/local-repo
stamp(){{ echo 2026-12-19T00:00:00+00:00; }}
record_event(){{ :; }}
fail(){{ echo "FAIL $1" > "$B/seal.result"; exit 1; }}
ssh_stub(){{ shift; local cmd=$1; if [[ "$cmd" == test\\ -f* ]]; then return 1; fi; return 0; }}
SSH=(ssh_stub)
acquire_and_fit powerboat
'''
            proc = subprocess.run(['bash', '-c', script], capture_output=True, text=True)
            self.assertEqual(proc.returncode, 1)
            self.assertIn('missing sources/misteross/scripts/quartus_jobs.py', (b_dir / 'seal.result').read_text())

            (b_dir / 'seal.result').unlink()
            proc_remote = subprocess.run(['bash', '-c', script.replace('acquire_and_fit powerboat', 'acquire_and_fit "$HOST"')],
                                         capture_output=True, text=True)
            self.assertEqual(proc_remote.returncode, 1)
            self.assertIn('missing sources/misteross/scripts/quartus_jobs.py', (b_dir / 'seal.result').read_text())

    def test_local_license_check_scans_retained_compile_log(self):
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        fn_start = remote.index('has_license_119013(){')
        fn_end = remote.index('\nDEADLINE=', fn_start)
        license_fn = remote[fn_start:fn_end]
        err = 'Error (119013): Current license file does not support the A5EB013BB23BE4SCS device\n'
        with tempfile.TemporaryDirectory() as directory:
            logs = Path(directory) / 'logs'
            remote_logs = logs / 'remote'
            remote_logs.mkdir(parents=True)

            def matches(host, result, log_dir):
                script = license_fn + f'''
HOST=fes-build-3090
if has_license_119013 {json.dumps(host)} {json.dumps(result)} {json.dumps(str(log_dir))}; then echo YES; else echo NO; fi
'''
                return subprocess.check_output(['bash', '-c', script], text=True).strip()

            # Remote failure in logs/remote/retained-compile.log must not trigger Powerboat check.
            (remote_logs / 'retained-compile.log').write_text(err)
            self.assertEqual(matches('powerboat', 'FAIL retained /tmp/compile.log', logs), 'NO')
            self.assertEqual(matches('fes-build-3090', 'FAIL retained /tmp/compile.log', remote_logs), 'YES')

            # Local failure in logs/retained-compile.log must trigger Powerboat check.
            (logs / 'retained-compile.log').write_text(err)
            self.assertEqual(matches('powerboat', 'FAIL retained /tmp/compile.log', logs), 'YES')

            # Local failure in logs/de25-quartus-*.log must also trigger Powerboat check.
            (logs / 'retained-compile.log').unlink()
            (logs / 'de25-quartus-fes.menu.log').write_text(err)
            self.assertEqual(matches('powerboat', 'FAIL producer failed', logs), 'YES')

            # Remote script clears stale retained-compile.log, skips license retry on DONE*,
            # and restores RUNNING before retrying from Powerboat to remote.
            self.assertIn('rm -f "$B/logs/retained-compile.log"', remote)
            self.assertIn('rm -f "$B/logs/remote/retained-compile.log"', remote)
            self.assertIn('if [[ "$r" != DONE* ]] && has_license_119013 "$h" "$r" "$license_log_dir"; then', remote)
            self.assertIn('cp "$B/seal.result" "$B/logs/local-pro-license-failure.result"', remote)

    def test_seal_start_keeps_core_sw_software_result(self):
        # core+sw: build.result holds the already-DONE kit-software build; the seal must not
        # clear it (only core-only seals own build.result), or hilq stays "waiting for sealed core".
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        self.assertNotIn('rm -f "$B/core-build.result" "$B/build.result"', remote)
        self.assertIn('[[ "$K" != core && "$K" != de25-core ]] || rm -f "$B/build.result"', remote)

    def test_runner_checks_and_smokes_every_package(self):
        runner = (self.dir / 'hil-de25-core.sh').read_text()
        self.assertIn('mapfile -t PACKAGE_LINES < "$B/core-build.result"', runner)
        self.assertIn('C_BOOT_SCREEN_TOOL="$SMOKE_TOOLS/de25_boot_screen.py"', runner)

    def test_hilq_selection_has_no_producer_names(self):
        routing = (self.dir / 'de25_hilq.py').read_text()
        self.assertNotIn('build_menu_package', routing)
        spec = importlib.util.spec_from_file_location('de25_hilq', self.dir / 'de25_hilq.py')
        hilq = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(hilq)
        self.assertEqual(hilq.de25_producer(['sources/misteross/boards/de25nano/pcxt/build.py']), 'de25:pr')
        self.assertEqual(hilq.kit_target(['sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv'], ['lane:lander']), 'D25')
        self.assertEqual(hilq.de25_producer(['sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv'], ['lane:lander']), 'de25:pr')
        self.assertEqual(hilq.de25_producer([], ['core:de25-pc386', 'core:de25-pcxt']), 'de25:pr')
        self.assertEqual(hilq.de25_producer([], ['core:de25-ALL']), 'de25:pr')
        self.assertIsNone(hilq.de25_producer(['sources/FogCast/internal/zx81machine/rom.go']))
        self.assertIsNone(hilq.kit_target(['sources/misteross/cores/fes-nes/rtl/nes.sv'], ['lane:lander']))
        self.assertIsNone(hilq.de25_producer(['sources/misteross/cores/fes-nes/rtl/nes.sv'], ['lane:lander']))
        self.assertIsNone(hilq.kit_target(['sources/misteross/cores/fes-pc386/rtl/cpu.v'], ['lane:lander']))
        self.assertIsNone(hilq.de25_producer(['sources/misteross/cores/fes-pc386/rtl/cpu.v'], ['lane:lander']))

    def test_poller_does_not_rearm_when_seal_result_exists(self):
        spec = importlib.util.spec_from_file_location('de25_hilq', self.dir / 'de25_hilq.py')
        hilq = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(hilq)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            pr, head = '260', 'a' * 40
            build = root / f'{pr}-{head[:8]}'
            build.mkdir()
            (build / 'seal.result').write_text('FAIL CANCELLED by Lander operator stop\n')
            entry = {'pr': pr, 'head': head, 'seal_producer': 'de25:auto',
                     'paths': ['sources/misteross/boards/de25nano/pcxt/fes_de25_pcxt_standard.v'],
                     'labels': ['core:de25-ALL']}
            hilq.arm_seal(entry, root)
            self.assertNotIn('seal_producer', entry)
            self.assertEqual(entry['seal_skipped'], 'seal.result already exists')
            self.assertFalse(hilq.needs_seal(root, pr, head))
            (build / 'seal.result').unlink()
            hilq.arm_seal(entry, root)
            self.assertEqual(entry['seal_producer'], 'de25:pr')
            self.assertTrue(hilq.needs_seal(root, pr, 'b' * 40))
            (build / 'seal.result').write_text('RUNNING\n')
            entry.pop('seal_skipped', None)
            hilq.arm_seal(entry, root)
            self.assertEqual(entry['seal_producer'], 'de25:pr')
            self.assertNotIn('seal_skipped', entry)
            self.assertTrue(hilq.needs_seal(root, pr, head))
            (build / 'seal.result').write_text('DONE /tmp/a.fcore ' + 'a' * 64 + ' fes.menu\n')
            self.assertFalse(hilq.needs_seal(root, pr, head))

    def test_running_marker_does_not_block_the_license_fallback(self):
        """de25-seal-remote.sh writes RUNNING, then re-invokes the sealer locally."""
        sealer = (self.dir / 'de25-seal-auto.sh').read_text()
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        self.assertLess(remote.index('echo RUNNING > "$B/seal.result"'),
                        remote.index('bash "$QH/de25-seal-auto.sh"'))
        start = sealer.index('# BEGIN seal_result_is_complete')
        end = sealer.index('# END seal_result_is_complete')
        function = sealer[start:end]
        with tempfile.TemporaryDirectory() as directory:
            result = Path(directory) / 'seal.result'
            def decide(text):
                result.write_text(text)
                script = function + f'''
if seal_result_is_complete {result}; then echo BLOCK; else echo PROCEED; fi
'''
                return subprocess.check_output(['bash', '-c', script], text=True).strip()
            self.assertEqual(decide('RUNNING\n'), 'PROCEED')
            self.assertEqual(decide('FAIL CANCELLED by Lander operator stop\n'), 'BLOCK')
            self.assertEqual(decide('FAIL DE25 producer plan failed\n'), 'BLOCK')
            self.assertEqual(decide('DONE /tmp/a.fcore ' + 'ab' * 32 + ' fes.menu\n'), 'BLOCK')
            result.unlink()
            missing = function + f'''
if seal_result_is_complete {result}; then echo BLOCK; else echo PROCEED; fi
'''
            self.assertEqual(subprocess.check_output(['bash', '-c', missing], text=True).strip(), 'PROCEED')

    @staticmethod
    def _bash4():
        for candidate in (shutil.which('bash'), '/opt/homebrew/bin/bash', '/usr/local/bin/bash'):
            if not candidate or not Path(candidate).is_file():
                continue
            if subprocess.run([candidate, '-c', 'declare -A x=([a]=1)'], capture_output=True).returncode == 0:
                return candidate
        return None

    def _run_remote_host_loop(self, *, exclude_hosts=None, host_probe_script='echo "OK mem_kib=16777216"',
                              powerboat_probe_script='echo "OK mem_kib=33554432"',
                              hetzner_probe_script='echo "disk-31000000000bytes"; return 14',
                              hetzner='fes-hetzner', host='fes-build-3090',
                              acquire_body='printf "DONE /tmp/a.fcore %064x fes.menu\\n" 1 > "$res"; return 0',
                              wait_cap=0, pre_loop=''):
        bash4 = self._bash4()
        if not bash4:
            self.skipTest('bash 4+ required for associative arrays in de25-seal-remote.sh')
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        probe_start = remote.index('declare -A PROBE_RESULT PROBE_MEM PROBE_OK')
        probe_end = remote.index('\nrun_host(){', probe_start)
        probe_section = remote[probe_start:probe_end]
        lic_start = remote.index('has_license_119013(){')
        lic_end = remote.index('\nDEADLINE=', lic_start)
        license_fn = remote[lic_start:lic_end]
        loop_start = remote.index('DEADLINE=')
        loop_end = remote.index('\n# Copy and verify every package', loop_start)
        loop_section = remote[loop_start:loop_end]

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            b_dir = root / 'builds/1-aaaaaaaa'
            rb_dir = root / 'remote/hilq/builds/1-aaaaaaaa'
            (b_dir / 'logs/remote').mkdir(parents=True)
            rb_dir.mkdir(parents=True)
            (b_dir / 'job-record.json').write_text('{"probes": [], "producers": []}\n')
            trace = root / 'trace.log'
            trace.write_text('')

            script = f'''
set -u
HOST={host}
HETZNER={hetzner}
HETZNER_TOOLROOT=/opt/hetzner-toolchains
PR=1
H={'a' * 40}
SELECTION=de25:pr
K=core
Q={shlex.quote(str(root))}
B={shlex.quote(str(b_dir))}
RW={shlex.quote(str(root / 'remote'))}
RB={shlex.quote(str(rb_dir))}
QUARTUS_PRO=/opt/quartus
WAIT_CAP={wait_cap}
WAIT_SLEEP=0
TRACE={shlex.quote(str(trace))}
export TRACE
PROBE={shlex.quote('printf "probe:powerboat\\n" >> "$TRACE"; ' + powerboat_probe_script)}
stamp(){{ echo 2026-12-27T00:00:00+00:00; }}
record_event(){{ printf 'event:%s=%s\\n' "$1" "$2" >> "$TRACE"; }}
fail(){{ printf 'FAIL %s\\n' "$1" > "$B/seal.result"; exit 1; }}
ssh_stub(){{
  local h=$1 cmd=$2
  if [[ "$cmd" == *bash\\ -c* ]]; then
    printf 'probe:%s\\n' "$h" >> "$TRACE"
    if [[ "$h" == fes-hetzner ]]; then {hetzner_probe_script}; return $?; fi
    {host_probe_script}
    return $?
  fi
  if [[ "$cmd" == cat\\ *seal.result* ]]; then
    cat "$RB/seal.result" 2>/dev/null
    return 0
  fi
  return 0
}}
SSH=(ssh_stub)
{probe_section}
copy_runner(){{ printf 'copy:%s\\n' "$1" >> "$TRACE"; }}
run_host(){{ printf 'preflight:%s:%s\\n' "$1" "$2" >> "$TRACE"; return 0; }}
acquire_and_fit(){{
  local h=$1 res="$B/seal.result"
  is_remote "$h" && res="$RB/seal.result"
  printf 'lease:%s\\n' "$h" >> "$TRACE"
  {acquire_body}
}}
{license_fn}
rsync(){{ :; }}
sleep(){{ printf 'sleep:%s\\n' "$1" >> "$TRACE"; }}
{pre_loop}
{loop_section}
echo "LOOP_EXITED:$h" >> "$TRACE"
'''
            env = dict(os.environ)
            if exclude_hosts is None:
                env.pop('DE25_EXCLUDE_HOSTS', None)
            else:
                env['DE25_EXCLUDE_HOSTS'] = exclude_hosts
            proc = subprocess.run([bash4, '-c', script], env=env, capture_output=True, text=True)
            seal_result = (b_dir / 'seal.result').read_text() if (b_dir / 'seal.result').exists() else ''
            seal_log = (b_dir / 'logs/seal.log').read_text() if (b_dir / 'logs/seal.log').exists() else ''
            return proc, trace.read_text().splitlines(), seal_result, seal_log

    def test_de25_exclude_hosts_keeps_powerboat_out_of_probe_selection_and_retry(self):
        # Healthy remote host: powerboat is never probed, selected, preflighted, or leased.
        proc, trace, _, _ = self._run_remote_host_loop(exclude_hosts='powerboat')
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn('probe:fes-build-3090', trace)
        self.assertIn('preflight:fes-build-3090:preflight', trace)
        self.assertIn('lease:fes-build-3090', trace)
        self.assertIn('LOOP_EXITED:fes-build-3090', trace)
        for step in trace:
            self.assertNotIn('powerboat', step)

        # Remote license 119013 rejection: must fail closed and never retry onto powerboat.
        err = 'Error (119013): Current license file does not support the A5EB013BB23BE4SCS device'
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            exclude_hosts='powerboat',
            acquire_body=f'printf "FAIL %s\\n" {shlex.quote(err)} > "$res"; return 1',
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn('DE25 Quartus Pro license rejected on fes-build-3090 (119013); no eligible untried host', seal_result)
        for step in trace:
            self.assertNotIn('powerboat', step)

        # Remote probe failure at deadline: fails with a clear message showing powerboat excluded.
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            exclude_hosts='powerboat',
            host_probe_script='echo "ssh-unreachable"; return 255',
            wait_cap=0,
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn('no eligible DE25 host: 3090=ssh-unreachable; Powerboat=excluded (DE25_EXCLUDE_HOSTS=powerboat)', seal_result)
        for step in trace:
            self.assertNotIn('powerboat', step)

        # Remote probe fails once then recovers within WAIT_CAP: waits and uses 3090, never powerboat.
        flaky_probe = (
            'n=$(grep -c "^probe:fes-build-3090$" "$TRACE"); '
            'if [ "$n" -eq 1 ]; then echo "ssh-unreachable"; return 255; fi; '
            'echo "OK mem_kib=16777216"'
        )
        proc, trace, _, seal_log = self._run_remote_host_loop(
            exclude_hosts='powerboat',
            host_probe_script=flaky_probe,
            wait_cap=5,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn('waiting for eligible DE25 host: 3090=ssh-unreachable; Powerboat=excluded (DE25_EXCLUDE_HOSTS=powerboat)', seal_log)
        self.assertIn('lease:fes-build-3090', trace)
        for step in trace:
            self.assertNotIn('powerboat', step)

        # Remote lease busy (rc=75) at deadline: never falls back to powerboat.
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            exclude_hosts='powerboat',
            acquire_body='return 75',
            wait_cap=0,
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn('no free seal slot before deadline: 3090=OK mem_kib=16777216; Powerboat=excluded (DE25_EXCLUDE_HOSTS=powerboat)', seal_result)
        for step in trace:
            self.assertNotIn('powerboat', step)

    def test_de25_exclude_hosts_unset_or_empty_preserves_powerboat_selection_and_retry(self):
        # Unset/empty: powerboat with higher memory is selected first as before.
        for exclude_val in (None, ''):
            with self.subTest(exclude_val=exclude_val):
                proc, trace, _, _ = self._run_remote_host_loop(exclude_hosts=exclude_val)
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertIn('probe:powerboat', trace)
                self.assertIn('lease:powerboat', trace)
                self.assertIn('LOOP_EXITED:powerboat', trace)

        # Unset: 3090 selected (higher mem), hits 119013, and still retries onto powerboat.
        err = 'Error (119013): Current license file does not support the A5EB013BB23BE4SCS device'
        acquire_retry = f'''
if [[ "$h" == "$HOST" ]]; then
  printf "FAIL %s\\n" {shlex.quote(err)} > "$res"
  return 1
fi
printf "DONE /tmp/a.fcore %064x fes.menu\\n" 1 > "$res"
return 0
'''
        proc, trace, _, _ = self._run_remote_host_loop(
            exclude_hosts=None,
            host_probe_script='echo "OK mem_kib=67108864"',
            powerboat_probe_script='echo "OK mem_kib=33554432"',
            acquire_body=acquire_retry,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn('lease:fes-build-3090', trace)
        self.assertIn('lease:powerboat', trace)
        self.assertIn('LOOP_EXITED:powerboat', trace)

    LICENSE_ERROR = 'Error (119013): Current license file does not support the A5EB013BB23BE4SCS device'
    HETZNER_OK = 'echo "OK mem_kib=1048576"; return 0'

    def test_hetzner_is_first_whenever_it_can_take_the_job(self):
        # Even with the least free memory: quartus_jobs.py pick has the same order.
        proc, trace, _, _ = self._run_remote_host_loop(hetzner_probe_script=self.HETZNER_OK)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual([t for t in trace if t.startswith('probe:')],
                         ['probe:fes-build-3090', 'probe:fes-hetzner', 'probe:powerboat'])
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-hetzner'])
        self.assertIn('event:host_selected=fes-hetzner', trace)
        self.assertIn('LOOP_EXITED:fes-hetzner', trace)

    def test_hetzner_below_its_disk_limit_leaves_the_order_of_the_others(self):
        for memory, first in ((67108864, 'fes-build-3090'), (33554432, 'powerboat'), (1048576, 'powerboat')):
            with self.subTest(memory=memory):
                proc, trace, _, _ = self._run_remote_host_loop(host_probe_script=f'echo "OK mem_kib={memory}"')
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertIn('probe:fes-hetzner', trace)
                self.assertEqual([t for t in trace if t.startswith('lease:')], [f'lease:{first}'])

    def test_a_busy_hetzner_falls_back_to_the_others_by_memory(self):
        busy = '[[ "$h" == fes-hetzner ]] && return 75; printf "DONE /tmp/a.fcore %064x fes.menu\\n" 1 > "$res"; return 0'
        proc, trace, _, _ = self._run_remote_host_loop(
            hetzner_probe_script=self.HETZNER_OK, host_probe_script='echo "OK mem_kib=67108864"', acquire_body=busy)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-hetzner', 'lease:fes-build-3090'])
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            hetzner_probe_script=self.HETZNER_OK, acquire_body='return 75')
        self.assertEqual(proc.returncode, 1)
        self.assertEqual([t for t in trace if t.startswith('lease:')],
                         ['lease:fes-hetzner', 'lease:powerboat', 'lease:fes-build-3090'])
        self.assertIn('no free seal slot before deadline: 3090=OK mem_kib=16777216; Powerboat=OK mem_kib=33554432; '
                      'Hetzner=OK mem_kib=1048576', seal_result)

    def test_a_rejected_license_on_hetzner_is_retried_once_elsewhere(self):
        rejected = f'printf "FAIL %s\\n" {shlex.quote(self.LICENSE_ERROR)} > "$res"; return 1'
        only_hetzner = (f'if [[ "$h" == fes-hetzner ]]; then {rejected}; fi; '
                        'printf "DONE /tmp/a.fcore %064x fes.menu\\n" 1 > "$res"; return 0')
        proc, trace, _, seal_log = self._run_remote_host_loop(
            hetzner_probe_script=self.HETZNER_OK, acquire_body=only_hetzner)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-hetzner', 'lease:powerboat'])
        self.assertIn('license rejected on fes-hetzner; retrying once', seal_log)
        # Rejected everywhere: the second host is the last one tried.
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            hetzner_probe_script=self.HETZNER_OK, acquire_body=rejected)
        self.assertEqual(proc.returncode, 1)
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-hetzner', 'lease:powerboat'])
        self.assertIn('license rejected on powerboat (119013)', seal_result)
        # Rejected on the 3090 host while Hetzner has no room and Powerboat is excluded.
        proc, trace, seal_result, _ = self._run_remote_host_loop(exclude_hosts='powerboat', acquire_body=rejected)
        self.assertEqual(proc.returncode, 1)
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-build-3090'])

    def test_hetzner_can_be_excluded_or_be_the_first_host(self):
        proc, trace, _, _ = self._run_remote_host_loop(exclude_hosts='fes-hetzner', hetzner_probe_script=self.HETZNER_OK)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertFalse([t for t in trace if 'hetzner' in t])
        proc, trace, seal_result, _ = self._run_remote_host_loop(exclude_hosts='fes-hetzner powerboat fes-build-3090', wait_cap=60)
        self.assertEqual(proc.returncode, 1)
        self.assertNotIn('sleep:0', trace)
        self.assertIn('Hetzner=excluded', seal_result)
        proc, trace, _, _ = self._run_remote_host_loop(
            host='fes-hetzner', hetzner_probe_script='echo "OK mem_kib=67108864"; return 0')
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual([t for t in trace if t.startswith('probe:')], ['probe:fes-hetzner', 'probe:powerboat'])
        self.assertEqual([t for t in trace if t.startswith('lease:')], ['lease:fes-hetzner'])

    def test_hetzner_runs_and_cleans_up_in_its_own_paths(self):
        bash4 = self._bash4()
        if not bash4:
            self.skipTest('bash 4+ required for associative arrays in de25-seal-remote.sh')
        remote = (self.dir / 'de25-seal-remote.sh').read_text()
        hosts = remote[remote.index('HOSTS=("$HOST")'):remote.index('\nprobe_summary(){')]
        run_host = remote[remote.index('run_host(){'):remote.index('\ncopy_runner(){')]
        cleanup = remote[remote.index('TRIAL_HOSTS=()'):remote.index("\ntrap 'cleanup_trials;")]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory); (root / 'logs').mkdir()
            script = f'''
set -u
HOST=fes-build-3090 HETZNER=fes-hetzner HETZNER_TOOLROOT=/hetzner/toolchains RW=/remote RB=/remote/hilq/builds/org-x-aaaaaaaa
REMOTE_REPO=/remote/fes LOCAL_REPO=/local/fes Q=/local/hilq B={shlex.quote(str(root))} PR=org-x H={'a' * 40} SELECTION=de25:org-x K=core
QUARTUS_PRO=/opt/quartus VENDOR=/opt/vendor.zip
ssh_stub(){{ printf 'ssh %s %s\\n' "$1" "$2"; [[ "$1" != fes-build-3090 || "$2" != *cleanup* ]]; }}
python3(){{ printf 'local %s\\n' "$*"; }}
SSH=(ssh_stub)
{hosts}
{run_host}
{cleanup}
run_host fes-hetzner fit; run_host fes-build-3090 fit
TRIAL_HOSTS=(fes-hetzner fes-build-3090 powerboat)
cleanup_trials
'''
            out = subprocess.run([bash4, '-c', script], capture_output=True, text=True)
            self.assertEqual(out.returncode, 0, out.stderr)
            hetzner, other = out.stdout.splitlines()
            self.assertIn("SEAL_Q='/remote/hilq' SEAL_R='/remote/fes' SEAL_TOOLROOT='/hetzner/toolchains'", hetzner)
            self.assertIn("SEAL_TOOLROOT='/remote/toolchains'", other)
            command = "python3 '/remote/hilq/org_trial_runner.py' cleanup '/remote/hilq/builds/org-x-aaaaaaaa' '/remote/fes'"
            # A failed cleanup is noted and the next host is still cleaned.
            self.assertEqual((root / 'logs/seal.log').read_text().splitlines(), [
                'ssh fes-hetzner ' + command, 'ssh fes-build-3090 ' + command,
                'WARN: trial cleanup failed on fes-build-3090',
                f'local /local/hilq/org_trial_runner.py cleanup {root} /local/fes'])

    def test_de25_exclude_hosts_guards_even_if_probe_ok_populated(self):
        # Defense-in-depth: comma-separated list with Powerboat excluded still blocks
        # eligibility and license retry even if PROBE_OK[powerboat]=1 were present.
        err = 'Error (119013): Current license file does not support the A5EB013BB23BE4SCS device'
        proc, trace, seal_result, _ = self._run_remote_host_loop(
            exclude_hosts='other, powerboat, fes-hetzner',
            acquire_body=f'printf "FAIL %s\\n" {shlex.quote(err)} > "$res"; return 1',
            pre_loop='probe_host(){ local h=$1; PROBE_OK[$h]=1; PROBE_MEM[$h]=99999999; PROBE_RESULT[$h]="forced"; }',
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn('DE25 Quartus Pro license rejected on fes-build-3090 (119013); no eligible untried host', seal_result)
        for step in trace:
            self.assertNotIn('powerboat', step)


def scope_head():
    return probed(**{
        'fes.menu': {None: ids()},
        'fes.ramtest': {None: ids()},
        'fes.pcxt-dos': {'xt': ids()},
        'fes.pc386': {'486sx': ids(), '486dx': ids()},
        'fes.pcp5': {None: ids()},
    })


class PrScopeTests(unittest.TestCase):
    def setUp(self):
        self.recipes = sp.registered()
        self.head = scope_head()

    def jobs(self, paths, **kwargs):
        jobs, scope = sp.plan_pr(self.recipes, self.head, paths, **kwargs)
        return jobs, scope

    def test_ramtest_producer_plans_its_one_package(self):
        jobs, scope = self.jobs([
            'sources/misteross/boards/de25nano/producers/build_ramtest_package.py',
            'sources/misteross/tests/test_build_de25_ramtest_package.py'])
        self.assertEqual([(j['core_id'], j['model']) for j in jobs], [('fes.ramtest', None)])
        self.assertEqual(jobs[0]['slug'], 'fes.ramtest')
        self.assertFalse(scope['capped'])
        self.assertEqual(len(scope['selection']), 1)

    def test_machine_cpu_change_plans_only_that_core(self):
        cpu = 'sources/misteross/boards/de25nano/pcxt/fes_de25_pcxt_standard.v'
        jobs, _ = self.jobs([cpu])
        self.assertEqual([(j['core_id'], j['model']) for j in jobs], [('fes.pcxt-dos', 'xt')])
        # Shared scanout and fes-common ride along on the same PR and must not add cores.
        mixed, scope = self.jobs([
            cpu,
            'sources/misteross/boards/de25nano/producers/build_pcxt_package.py',
            'sources/misteross/boards/de25nano/scanout/machine_findings.py',
            'sources/misteross/cores/fes-pcxt/rtl/pcxt_cpu.sv',
            'sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v',
            'sources/misteross/boards/de25nano/machine/board.py'])
        self.assertEqual([(j['core_id'], j['model']) for j in mixed], [('fes.pcxt-dos', 'xt')])
        self.assertFalse(scope['capped'])

    def test_pcp5_core_rtl_only_plans_only_fes_pcp5(self):
        path = 'sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv'
        self.assertEqual(sp.pr_probe_ids([path], self.recipes, 'fes.menu'), {'fes.pcp5'})
        jobs, scope = self.jobs([path])
        self.assertEqual([(j['core_id'], j['model'], j['slug'], j['package_core_id']) for j in jobs], [
            ('fes.pcp5', None, 'fes.pcp5', 'fes.pcp5')])
        self.assertEqual(jobs[0]['producer_script'], 'boards/de25nano/producers/build_pcp5_package.py')
        self.assertEqual(scope['selection'], [('fes.pcp5', None)])
        self.assertFalse(scope['capped'])

    def test_a_named_model_is_the_only_model(self):
        jobs, _ = self.jobs(['sources/misteross/boards/de25nano/pc386/486dx/top.v'])
        self.assertEqual([(j['core_id'], j['model']) for j in jobs], [('fes.pc386', '486dx')])

    def test_shared_scanout_and_board_plan_one_representative(self):
        for path in (
                'sources/misteross/boards/de25nano/scanout/machine_findings.py',
                'sources/misteross/boards/de25nano/machine/board.py',
                'sources/mister-packages/packages/board/de25_nano.yaml'):
            jobs, scope = self.jobs([path])
            self.assertEqual([j['slug'] for j in jobs], ['fes.menu'], path)
            self.assertEqual(scope['representative'], 'fes.menu')
            self.assertFalse(scope['capped'])

    def test_unrecognised_path_plans_one_representative(self):
        jobs, scope = self.jobs(['vendor/no-such-component.bin'])
        self.assertEqual([(j['core_id'], j['model']) for j in jobs], [('fes.menu', None)])
        self.assertIn('representative', jobs[0]['reason'])
        self.assertFalse(scope['capped'])

    def test_cap_truncates_and_records_the_drop(self):
        paths = [
            'sources/misteross/boards/de25nano/pcxt/build.py',
            'sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv',
            'sources/misteross/boards/de25nano/pc386/build.py']
        jobs, scope = self.jobs(paths)
        self.assertEqual([(j['core_id'], j['model']) for j in jobs],
                         [('fes.pc386', '486sx'), ('fes.pcp5', None)])
        self.assertTrue(scope['capped'])
        self.assertEqual(scope['cap'], 2)
        self.assertEqual(scope['dropped'], ['fes.pcxt-dos@xt'])
        self.assertIn(sp.CAP_BANNER, scope['note'])
        self.assertIn('nightly', scope['note'])
        jobs, scope = self.jobs(paths, cap=4)
        self.assertEqual([j['core_id'] for j in jobs], ['fes.pc386', 'fes.pcp5', 'fes.pcxt-dos'])
        self.assertFalse(scope['capped'])
        with mock.patch.dict('os.environ', {'DE25_PR_SEAL_CAP': '1'}, clear=False):
            scoped = sp.pr_selection(paths, self.recipes,
                                     {core: self.head[core]['models'] for core in self.head})
        self.assertEqual(scoped['cap'], 1)
        self.assertEqual(scoped['jobs'], ['fes.pc386@486sx'])
        self.assertTrue(scoped['capped'])

    def test_nightly_full_plan_is_unchanged(self):
        base = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids()},
                         'fes.example': {'48': ids('a'), '128': ids('b')}, 'fes.pcxt-dos': {'xt': ids()}})
        head = probed(**{'fes.menu': {None: ids()}, 'fes.ramtest': {None: ids(toolchain='t2')},
                         'fes.example': {'48': ids('a2'), '128': ids('b'), 'plus3': ids('c')},
                         'fes.pcxt-dos': {'xt': ids()}})
        recipes = {core: self.recipes[core] for core in head if core != 'fes.example'}
        recipes['fes.example'] = dataclasses.replace(self.recipes['fes.menu'], core_id='fes.example')
        jobs = sp.plan(recipes, head, None, base)
        self.assertEqual([(j['slug'], j['reason']) for j in jobs], [
            ('fes.ramtest', 'toolchain selection changed'),
            ('fes.example-48', 'design identity changed'),
            ('fes.example-plus3', 'new or undescribed at the merge base')])
        self.assertIsNone(sp.parse_selection('auto', self.recipes))
        self.assertEqual({core for core, _ in sp.parse_selection('all', self.recipes)}, set(self.recipes))
        # The same shared path that the nightly identity plan would spread is one PR job.
        shared, scope = self.jobs(['sources/misteross/boards/de25nano/scanout/fes_de25_min_scanout.v'])
        self.assertEqual([j['slug'] for j in shared], ['fes.menu'])
        self.assertGreater(len(jobs), len(shared))
        self.assertNotEqual(scope['jobs'], [j['slug'] for j in jobs])

    def test_scope_record_is_not_a_package_line(self):
        _, scope = self.jobs([
            'sources/misteross/boards/de25nano/pcxt/build.py',
            'sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv',
            'sources/misteross/cores/fes-pc386/rtl/cpu.v'])
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            sp.write_scope(root, scope)
            text = (root / 'seal.scope').read_text()
            self.assertIn('capped=yes', text)
            self.assertNotIn('DONE ', text)
            entry = {'seal_producer': 'de25:pr'}
            sp.record_scope(entry, scope)
            self.assertTrue(entry['seal_scope_capped'])
            self.assertEqual(entry['seal_scope']['mode'], 'pr')
            self.assertEqual(entry['seal_scope']['cap'], 2)


if __name__ == '__main__':
    unittest.main()
