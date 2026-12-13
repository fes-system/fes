from pathlib import Path
import tempfile
import unittest
from unittest import mock

from boards.de25nano.pc386 import build as pc386_board
from boards.de25nano.producers import build_pc386_package as pc386_producer
from scripts import fes_build_common, toolchain_cache, yosys_netlist

ROOT = Path(__file__).resolve().parents[1]


class De25Pc386GpuOffTests(unittest.TestCase):
    def test_pc386_authenticates_the_locked_yosys_from_the_off_slot(self):
        authenticated = mock.Mock(path=Path('/cache/yosys'), identity='locked-yosys')
        with tempfile.TemporaryDirectory() as directory:
            cache = Path(directory)
            with mock.patch.object(fes_build_common, '_authenticate_tools',
                                   return_value={'yosys': authenticated}) as verify:
                result = pc386_board.authenticate_front_end(cache_root=cache)

        self.assertIs(result, authenticated)
        self.assertEqual(verify.call_args.kwargs['lock_path'], ROOT / 'cores/fes-pc386/toolchain.lock')
        self.assertEqual(verify.call_args.kwargs['gpu_router'], 'OFF')
        self.assertEqual(verify.call_args.kwargs['expected_configuration'], {
            'nextpnr': 'gpu-router=OFF; hip-architectures=unused'})
        self.assertEqual(pc386_producer.MACHINE.gpu_router, 'OFF')

    def test_off_compiler_inventory_uses_injected_host_without_gpu_compilers(self):
        commands = (
            'git', 'cc', 'c++', 'gcc-14', 'g++-14', 'cmake', 'ninja', 'make', 'perl', 'python3', 'python3-config',
            'pkg-config', 'autoconf', 'flex', 'bison', 'help2man', 'install', 'find', 'mkdir',
            'tee', 'sha256sum', 'sed', 'grep', 'sort', 'cut', 'tr', 'head', 'dirname', 'rm',
            'cp', 'mv', 'chmod', 'ln', 'ar', 'ranlib', 'as', 'ld', 'strip', 'env',
        )
        with tempfile.TemporaryDirectory() as directory:
            fake_bin = Path(directory) / 'bin'
            fake_bin.mkdir()
            for command in commands:
                path = fake_bin / command
                path.write_text('#!/bin/sh\nprintf "fixture %s\\n" "$0"\n' % command)
                path.chmod(0o755)
            environment = {'PATH': str(fake_bin), 'HOME': directory}
            with mock.patch.object(toolchain_cache, '_dependency_inventory', return_value={}), \
                    mock.patch.object(toolchain_cache, '_command_identity',
                                      wraps=toolchain_cache._command_identity) as probe:
                inventory = toolchain_cache.compiler_inventory('OFF', environment=environment)

        self.assertNotIn('hipcc', inventory['commands'])
        self.assertNotIn('nvcc', inventory['commands'])
        probed_names = [call.args[0] for call in probe.call_args_list]
        self.assertNotIn('hipcc', probed_names)
        self.assertNotIn('nvcc', probed_names)
        self.assertEqual(inventory['commands']['git']['path'], str(fake_bin / 'git'))
        self.assertEqual(inventory['commands']['bash']['path'], str(Path('/bin/bash').resolve()))


if __name__ == '__main__':
    unittest.main()
