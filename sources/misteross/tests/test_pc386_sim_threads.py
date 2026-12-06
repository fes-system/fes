# SPDX-License-Identifier: MIT
"""sim_fes_pc386.py --threads: Verilator --threads, in a build directory of its own."""
import subprocess
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

from scripts import sim_fes_pc386 as sim


class ThreadsTest(unittest.TestCase):
    def verilate(self, **kwargs) -> list[str]:
        with tempfile.TemporaryDirectory() as directory, \
                mock.patch.object(sim, 'OUTPUT', Path(directory)), \
                mock.patch.object(sim, 'verilator_supports_procassinit', return_value=False), \
                mock.patch.object(sim.subprocess, 'run',
                                  return_value=subprocess.CompletedProcess([], 0)) as run:
            sim.verilate('verilator', 'machine', 'pc386_audio', (), None, [], 1, **kwargs)
        return run.call_args.args[0]

    def test_threads_reach_verilator_only_when_asked(self):
        self.assertNotIn('--threads', self.verilate())
        self.assertNotIn('--threads', self.verilate(threads=1))
        command = self.verilate(threads=4)
        self.assertEqual(command[command.index('--threads') + 1], '4')

    def test_threads_size_the_runtime_context(self):
        # machine_tb sets its VerilatedContext to FES_PC386_THREADS; without it the context stays as it was.
        cflags = lambda command: command[command.index('-CFLAGS') + 1]
        self.assertNotIn('FES_PC386_THREADS', cflags(self.verilate()))
        self.assertIn('-DFES_PC386_THREADS=4', cflags(self.verilate(threads=4)))
        source = (sim.CORE / 'sim/machine_tb.cpp').read_text()
        self.assertIn('Verilated::threadContextp()->threads(FES_PC386_THREADS);', source)

    def test_machine_build_directory(self):
        self.assertEqual(sim.machine_build('machine', 1), 'machine')
        self.assertEqual(sim.machine_build('machine', 4), 'machine-t4')
        self.assertEqual(sim.machine_build('machine-i486dx', 2), 'machine-i486dx-t2')

    def built(self, threads: int | None) -> list[tuple[str, str, int]]:
        args = types.SimpleNamespace(verilator='verilator', jobs=1, cpu_level=3, cpu_core='i386')
        if threads is not None:
            args.threads = threads
        builds = []

        def verilate(verilator, name, top, rtl, testbench, linked, jobs, *rest, threads=1, **kwargs):
            builds.append((name, top, threads))
            return Path('obj') / f'V{top}__ALL.a'

        with mock.patch.object(sim, 'verilate', side_effect=verilate), \
                mock.patch.object(sim, 'write_cpu_profile_layout'):
            sim.machine_testbench(args, [])
        return builds

    def test_machine_testbench_default_is_single_threaded_in_machine(self):
        for threads in (None, 1):
            with self.subTest(threads=threads):
                self.assertEqual(self.built(threads), [('machine', 'fes_i386_cpu', 1), ('machine', 'pc386_audio', 1),
                                                       ('machine', 'pc386_machine', 1)])

    def test_threaded_machine_testbench_builds_apart(self):
        self.assertEqual(self.built(4), [('machine-t4', 'fes_i386_cpu', 4), ('machine-t4', 'pc386_audio', 4),
                                         ('machine-t4', 'pc386_machine', 4)])


class ThreadsArgumentsTest(unittest.TestCase):
    def main(self, *argv: str) -> str:
        with mock.patch('sys.argv', ['sim_fes_pc386.py', *argv]), \
                mock.patch('sys.stderr', new_callable=__import__('io').StringIO) as stderr, \
                self.assertRaises(SystemExit):
            sim.main()
        return stderr.getvalue()

    def test_threads_need_a_machine_suite_and_a_count(self):
        self.assertIn('--threads builds machine_tb', self.main('--suite', 'system', '--threads', '4'))
        self.assertIn('--threads builds machine_tb', self.main('--suite', 'all', '--threads', '2'))
        self.assertIn('--threads is 1 or more', self.main('--suite', 'boot', '--threads', '0'))


if __name__ == '__main__':
    unittest.main()
