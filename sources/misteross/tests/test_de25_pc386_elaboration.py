"""The DE25 pc386/pcp5 netlist does not depend on where the checkout sits.

Yosys names a function's result wire after its file's path and keeps the top
module's src attribute, so an absolute path handed to it moved every seal's
net names with its run directory, and a passing Quartus seed stopped passing.
boards/de25nano/pc386/build.py elaborate gives Yosys only paths relative to
the checkout. The Yosys case runs only when FES_YOSYS names the pc386 lock's
Yosys (as tests/test_yosys_netlist.py)."""
from pathlib import Path
from types import SimpleNamespace
from unittest import mock
import importlib.util
import os
import shutil
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import yosys_netlist  # noqa: E402

YOSYS = shutil.which(os.environ.get('FES_YOSYS', '')) if os.environ.get('FES_YOSYS') else None

# A function called in a submodule's continuous assignment: flatten keeps its
# result wire under a public name built from the function's file path.
DESIGN = b"""module leaf(input wire sel, input wire [6:0] a, input wire [6:0] b, output wire [15:0] q);
    function automatic [7:0] encode(input [6:0] v);
        encode = sel ? {1'b0, v} : {v[3:0], v[6:3]};
    endfunction
    wire [15:0] pair = {encode(a), encode(b)};
    assign q = pair;
endmodule
module top(input wire sel, input wire [6:0] a, input wire [6:0] b, output wire [15:0] q);
    leaf u(.sel(sel), .a(a), .b(b), .q(q));
endmodule
"""


def load_build():
    spec = importlib.util.spec_from_file_location('test_de25_pc386_elaboration_build',
                                                  ROOT / 'boards/de25nano/pc386/build.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


build = load_build()


def two_roots(temporary):
    """Two checkout roots at different paths of different lengths."""
    return Path(temporary) / 'a', Path(temporary) / 'second-checkout/with/a/longer/path'


def elaborate(root, yosys):
    return build.elaborate(root, yosys, {'leaf.sv': DESIGN}, [f'{build.ELABORATION}/leaf.sv'],
                           top='top', includes=(), parameters={})


class ProgramTest(unittest.TestCase):
    def test_the_program_names_no_checkout_path(self):
        scripts = []

        def run(yosys, script, *, cwd, program_file, log):
            scripts.append(script)
            log.write_text('')
            (Path(cwd) / build.ELABORATION / 'top.v').write_text('module top; endmodule\n')

        with tempfile.TemporaryDirectory() as temporary, mock.patch.object(build.yosys_netlist, 'run', run):
            roots = two_roots(temporary)
            for root in roots:
                elaborate(root, 'yosys')
            self.assertEqual(scripts[0], scripts[1])
            self.assertNotIn(temporary, scripts[0])

    def test_an_absolute_source_or_include_is_refused(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            with self.assertRaisesRegex(ValueError, 'relative to the checkout'):
                build.elaborate(root, 'yosys', {}, [str(root / build.ELABORATION / 'leaf.sv')], top='top',
                                includes=(), parameters={})
            with self.assertRaisesRegex(ValueError, 'relative to the checkout'):
                build.elaborate(root, 'yosys', {}, ['leaf.sv'], top='top', includes=(str(root),), parameters={})

    def test_the_machine_hands_yosys_only_checkout_relative_paths(self):
        """Both models, the 486DX with its derived CPU and forks staged, as pcp5 elaborates it too."""
        sources = build.board.capture(build, model=build.DX_MODEL)
        for model in build.MODELS:
            calls = []

            def elaborate(root, yosys, staged, machine, **arguments):
                calls.append((staged, machine, arguments))
                return b'module pc386_system; endmodule\n'

            files, cpu, _ = build.elaboration(sources, model, drop_presenter=True)
            with mock.patch.object(build, 'elaborate', elaborate), \
                    mock.patch.object(build.sealer, 'check_rom'), \
                    mock.patch.object(build, 'FRONT_END', SimpleNamespace(path='yosys')):
                build.machine_netlist(sources, files, model, cpu)
            [(staged, machine, arguments)] = calls
            for path in (*machine, *arguments['includes']):
                self.assertFalse(Path(path).is_absolute(), path)
            staged_paths = {path for path in machine if path.startswith(build.ELABORATION + '/')}
            self.assertEqual(staged_paths, {f'{build.ELABORATION}/{name}' for name in staged})
            self.assertEqual('fes_i386_cpu.sv' in staged, cpu is not None)


    def test_fes_at_rom_is_staged_with_the_selected_parameter(self):
        sources = build.board.capture(build, model='486sx')
        files, cpu, _ = build.elaboration(sources, '486sx', drop_presenter=True)
        with mock.patch.object(build, 'elaborate', return_value=b'module pc386_system; endmodule\n') as elaborate, \
                mock.patch.object(build, 'checked_fes_bios', return_value=b'selected hex'), \
                mock.patch.object(build.sealer, 'check_rom') as locked_rom, \
                mock.patch.object(build, 'FRONT_END', SimpleNamespace(path='yosys')):
            build.machine_netlist(sources, files, '486sx', cpu, fes_bios=True)
        locked_rom.assert_not_called()
        staged = elaborate.call_args.args[2]
        self.assertEqual(staged['fes-at.hex'], b'selected hex')
        rom_argument = f'"{build.ELABORATION}/fes-at.hex"'
        self.assertIn(f'parameter ROM_HEX = {rom_argument}'.encode(), staged['pc386_rom.sv'])
        self.assertIn(f'{build.ELABORATION}/pc386_rom.sv', elaborate.call_args.args[3])
        self.assertIn(f'parameter ROM_HEX = {rom_argument}'.encode(), staged['pc386_system.sv'])

    def test_fes_at_rejects_mismatched_firmware_before_elaboration(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            lock = root / build.FES_BIOS_LOCK
            lock.parent.mkdir(parents=True)
            lock.write_bytes((ROOT / build.FES_BIOS_LOCK).read_bytes())
            images = root / build.FES_BIOS_OUTPUT
            images.mkdir(parents=True)
            (images / 'fes-at.bin').write_bytes(b'wrong system BIOS')
            with self.assertRaisesRegex(ValueError, 'fes-at.bin differs'):
                build.checked_fes_bios(root)


@unittest.skipUnless(YOSYS, "set FES_YOSYS to the pc386 lock's Yosys")
class YosysTest(unittest.TestCase):
    def test_two_checkouts_elaborate_identical_bytes(self):
        with tempfile.TemporaryDirectory() as temporary:
            netlists = [elaborate(root, YOSYS) for root in two_roots(temporary)]
        text = netlists[0].decode()
        # The function-result wire is there, named for the run-relative path only.
        self.assertIn('u_encode_func_build_de25_pc386_elaboration_leaf_sv_', text)
        self.assertNotIn(temporary, text)
        self.assertNotIn(temporary.strip('/').replace('/', '_'), text)
        self.assertEqual(netlists[0], netlists[1])


if __name__ == '__main__':
    unittest.main()
