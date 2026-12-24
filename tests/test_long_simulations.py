import ast
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path[:0] = [str(ROOT), str(ROOT / 'sources/misteross/scripts')]

from scripts.long_simulations import LONG_SIMULATIONS, plan, unchanged
import sim_fes_pcxt


class LongSimulationTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.git('init', '-q')
        self.base = self.commit('README.md')

    def git(self, *args):
        return subprocess.check_output(['git', '-C', str(self.root), '-c', 'user.name=t', '-c',
                                        'user.email=t@example.invalid', *args], text=True).strip()

    def commit(self, path):
        path = self.root / path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text((path.read_text() if path.exists() else '') + 'change\n')
        self.git('add', '-A')
        self.git('commit', '-q', '-m', 'change')
        return self.git('rev-parse', 'HEAD')

    def names(self, before, after):
        return {row['simulation'] for row in plan(before, after, self.root)}

    def test_a_push_plans_only_the_simulations_whose_inputs_changed(self):
        zx81 = self.commit('sources/misteross/cores/fes-zx81/rtl/zx81_machine.sv')
        self.assertEqual(plan(self.base, zx81, self.root),
                         [dict(simulation='zx81-openrom', target=target)
                          for target in ('sim-fes-zx81-openrom', 'sim-fes-zx80-openrom')])
        pcxt = self.commit('sources/misteross/cores/fes-pcxt/rtl/pcxt_cpu.sv')
        self.assertEqual(self.names(zx81, pcxt), {'pcxt-com'})
        self.assertEqual(self.names(self.base, pcxt), set(LONG_SIMULATIONS))

    def test_a_workflow_change_or_an_unknown_base_plans_them_all(self):
        head = self.commit('.github/workflows/long-simulations.yml')
        self.assertEqual(self.names(self.base, head), set(LONG_SIMULATIONS))
        self.assertEqual(self.names('0' * 40, head), set(LONG_SIMULATIONS))

    def test_a_result_counts_until_an_input_changes(self):
        other = self.commit('sources/misteross/cores/fes-pong/pong.v')
        notes = self.commit('sources/misteross/cores/fes-pcxt/README.md')
        self.assertTrue(unchanged('pcxt-com', self.base, notes, self.root))
        self.assertFalse(unchanged('pcxt-com', notes, other, self.root))  # Not in its history.
        changed = self.commit('sources/misteross/cores/fes-pcxt/sim/dos_tb.cpp')
        self.assertFalse(unchanged('pcxt-com', notes, changed, self.root))
        self.assertTrue(unchanged('zx81-openrom', notes, changed, self.root))

    def test_paths_exist_and_cover_what_the_pcxt_machine_compiles(self):
        for simulation in LONG_SIMULATIONS.values():
            for path in simulation.paths:
                self.assertTrue((ROOT / path).is_dir() if path.endswith('/') else (ROOT / path).is_file(), path)
        paths = LONG_SIMULATIONS['pcxt-com'].paths
        for source in (*sim_fes_pcxt.SYSTEM_SOURCES, 'cores/fes-common/rtl/fes_computer_mailbox.v'):
            self.assertTrue(('sources/misteross/' + source).startswith(paths), source)

    def test_paths_cover_the_compiler_and_every_script_the_simulations_import(self):
        scripts = ROOT / 'sources/misteross/scripts'
        for name, todo in (('pcxt-com', ['sim_fes_pcxt_dos']),
                           ('zx81-openrom', ['build_zx81_openrom', 'verilator_waivers'])):
            paths, seen = LONG_SIMULATIONS[name].paths, set()
            self.assertIn('scripts/ci_verilator.sh', paths)
            while todo:
                module = todo.pop()
                if module in seen or not (scripts / f'{module}.py').is_file():
                    continue
                seen.add(module)
                self.assertIn(f'sources/misteross/scripts/{module}.py', paths)
                for node in ast.walk(ast.parse((scripts / f'{module}.py').read_text())):
                    if isinstance(node, ast.Import):
                        todo += [alias.name for alias in node.names]
                    elif isinstance(node, ast.ImportFrom):
                        todo.append(node.module)


if __name__ == '__main__':
    unittest.main()
