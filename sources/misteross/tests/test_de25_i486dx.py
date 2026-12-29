"""The DE25's i486DX derivation and forks (boards/de25nano/pc386/i486dx), and the DE25 system bench's DX."""
from pathlib import Path
from types import SimpleNamespace
from unittest import mock
import importlib.util
import inspect
import json
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import yosys_netlist  # noqa: E402


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, ROOT / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


dx = load('boards/de25nano/pc386/i486dx/derive.py', 'test_i486dx_derive')
board = load('boards/de25nano/pc386/derive.py', 'test_pc386_derive')
CONST = re.compile(r"\d+'s?([bodh])([0-9a-fA-F_]+)")


def load_bench():
    """boards/de25nano/pc386/sim.py. It puts its own directory on sys.path and imports derive and i486dx from
    it by those bare names; both are undone once it is loaded, so no later test sees them."""
    path, modules = list(sys.path), set(sys.modules)
    try:
        return load('boards/de25nano/pc386/sim.py', 'test_de25_pc386_sim')
    finally:
        sys.path[:] = path
        for name in set(sys.modules) - modules:
            if name.split('.')[0] in ('derive', 'i486dx'):
                del sys.modules[name]


def elaborated(ast_path):
    """Verilator's --json-only output: for each module, by its original name, the numeric parameter values of
    each of its elaborated copies."""
    modules = {}
    for module in json.loads(Path(ast_path).read_text()).get('modulesp', []):
        values = {}
        for var in module.get('stmtsp', []):
            if var.get('type') != 'VAR' or not var.get('isParam'):
                continue
            for const in var.get('valuep', []):
                if const.get('type') != 'CONST':
                    continue
                match = CONST.fullmatch(const.get('name', ''))
                if match:
                    values[var.get('name')] = int(match[2].replace('_', ''), {'b': 2, 'o': 8, 'd': 10, 'h': 16}[match[1]])
        modules.setdefault(module.get('origName'), []).append(values)
    return modules


class I486dxDeriveTest(unittest.TestCase):
    def test_the_cpu_derives_with_every_anchor(self):
        data, record = dx.derive_cpu((ROOT / dx.CPU_UPSTREAM).read_bytes())
        text = data.decode()
        self.assertEqual(re.findall(r'^module (\w+)', text, re.M), ['fes_i486dx_cpu'])
        self.assertIn('    fes_i486dx_l1i l1i (\n', text)
        self.assertIn('    fes_i386_l1d l1d (\n', text)
        self.assertIn('    fes_i486dx_dfwd dfwd (\n', text)
        self.assertIn('    fes_i486dx_agu agu (\n', text)
        self.assertIn('ag_late_scale <= late_scale;', text)
        self.assertNotIn('fes_i386_l1i l1i', text)
        self.assertNotIn('fes_i386_dfwd dfwd', text)
        self.assertNotIn('fes_i386_agu agu', text)
        self.assertNotIn("d_out.ldfwd = 1'b0;", text)
        self.assertIn('d_out.ldfwd = u.cls == fes_i386_pkg::UOP_ALU', text)
        self.assertEqual(text.count(f'fes_i486dx_x87 #(.QUEUE_DEPTH({dx.QUEUE_DEPTH})) x87'), 1)
        self.assertEqual(len(record['changes']), len(dx.CPU_EDITS) + 1)

    def test_queue_depth_is_bound_for_each_benchmark(self):
        source = (ROOT / dx.CPU_UPSTREAM).read_bytes()
        for depth in (2, 4):
            data, _ = dx.derive_cpu(source, rename=False, queue_depth=depth)
            self.assertIn(f'fes_i486dx_x87 #(.QUEUE_DEPTH({depth})) x87'.encode(), data)
        with self.assertRaisesRegex(ValueError, 'queue depth'):
            dx.derive_cpu(source, queue_depth=3)

    def test_the_benches_form_keeps_the_upstream_name_and_every_other_edit(self):
        source = (ROOT / dx.CPU_UPSTREAM).read_bytes()
        bench, _ = dx.derive_cpu(source, rename=False)
        synth, _ = dx.derive_cpu(source)
        self.assertEqual(re.findall(r'^module (\w+)', bench.decode(), re.M), ['fes_i386_cpu'])
        self.assertEqual(bench.replace(b'module fes_i386_cpu #(', b'module fes_i486dx_cpu #('), synth)

    def test_a_moved_anchor_fails(self):
        source = (ROOT / dx.CPU_UPSTREAM).read_bytes()
        with self.assertRaisesRegex(ValueError, 'anchor'):
            dx.derive_cpu(source.replace(b'    fes_i386_dfwd dfwd (\n', b'    fes_i386_dfwd dfwd_moved (\n'))

    def test_the_forks_are_synced_with_their_upstream(self):
        dx.check_forks(ROOT)
        for upstream, (fork, _) in dx.FORKS.items():
            name = Path(fork).stem
            text = (ROOT / fork).read_text()
            self.assertEqual(re.findall(r'^module (\w+)', text, re.M), [name])
            self.assertIn(upstream, text)  # the header names its upstream

    def test_the_source_list_replaces_only_the_cpu_l1i_and_x87(self):
        swapped = dx.cpu_sources(yosys_netlist.CPU_SOURCES, '/derived/fes_i486dx_cpu.sv')
        changed = {old: new for old, new in zip(yosys_netlist.CPU_SOURCES, swapped) if old != new}
        self.assertEqual(set(changed), {dx.CPU_UPSTREAM, dx.I386 + 'fes_i386_l1i.sv', dx.I386 + 'fes_i386_x87.sv',
                                        dx.I386 + 'fes_x87_slow.sv', dx.I386 + 'fes_x87_trans.sv',
                                        dx.I386 + 'fes_i386_dfwd.sv', dx.I386 + 'fes_i386_agu.sv'})
        self.assertEqual(changed[dx.CPU_UPSTREAM], '/derived/fes_i486dx_cpu.sv')

    def test_the_de10_cpu_closure_names_no_dx_file(self):
        self.assertFalse([path for path in yosys_netlist.CPU_SOURCES if 'i486dx' in path])

    def test_only_the_dx_system_instantiates_the_dx(self):
        sx, _ = board.retarget_system((ROOT / 'cores/fes-pc386/rtl/pc386_system.sv').read_bytes())
        self.assertIn(b'    fes_i386_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n', sx)
        data, record = board.retarget_system_cpu(sx)
        self.assertIn(b'    fes_i486dx_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n', data)
        self.assertNotIn(b'fes_i386_cpu #(', data)
        cache = b"fes_i486dx_read_cache #(.INDEX_BITS(13), .RAM_MIB(RAM_MIB), .MAX_BURST(2), .BANK_HIGH_INDEX(1'b1), .NEXT_LINE_PREFETCH(1'b1)) read_cache ("
        self.assertEqual(data.count(cache), 1)
        self.assertEqual(data.count(b'.idle(read_cache_idle)'), 1)
        self.assertEqual(data.count(b'.idle(rom_port_idle)'), 1)
        for change in reversed(record["changes"]):
            data = data.replace(change["after"].encode(), change["before"].encode(), 1)
        self.assertEqual(data, sx)


class DE25ModelsTest(unittest.TestCase):
    """Each DE25 pc386 model builds its own elaboration, and --model 486dx builds the DX or refuses."""

    @classmethod
    def setUpClass(cls):
        cls.build = load('boards/de25nano/pc386/build.py', 'test_pc386_build')
        cls.sources = cls.build.board.capture(cls.build, model='486dx')

    def model(self, model):
        files, cpu, _ = self.build.elaboration(self.sources, model)
        return files, cpu, self.build.machine_parameters(model)

    def test_the_models(self):
        self.assertEqual(tuple(self.build.MODELS), ('486dx', '486sx'))
        self.assertEqual(self.build.selected(), '486dx')
        producer = load('boards/de25nano/producers/build_pc386_package.py', 'test_pc386_producer')
        self.assertEqual(producer.default_seed(), 3)
        self.assertEqual(producer.default_seed('486dx'), 3)
        self.assertEqual(producer.default_seed('486sx'), 1)
        clock = self.build.model_clock('486dx')
        self.assertEqual((clock['c0'], clock['mhz']), (25, '125.333333'))
        self.assertNotEqual(clock['pll_ip'], self.build.model_clock('486sx')['pll_ip'])

    def test_the_486sx_is_fes_i386_cpu_at_i486_1_without_the_387(self):
        files, cpu, parameters = self.model('486sx')
        self.assertIn(b'    fes_i386_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n', files['pc386_system.sv'])
        self.assertNotIn(b'fes_i486dx_cpu', files['pc386_system.sv'])
        self.assertIsNone(cpu)
        self.assertEqual(parameters['I486'], 1)
        self.assertNotIn('X87_PRESENT', parameters)

    def test_the_486dx_is_fes_i486dx_cpu_with_the_387(self):
        files, cpu, parameters = self.model('486dx')
        self.assertIn(b'    fes_i486dx_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n', files['pc386_system.sv'])
        self.assertEqual(re.findall(rb'^module (\w+)', cpu, re.M), [b'fes_i486dx_cpu'])
        self.assertEqual((parameters['I486'], parameters['X87_PRESENT']), (1, 1))

    def test_the_models_differ_in_the_cpu_and_clock(self):
        sx, _, psx = self.model('486sx')
        dxf, _, pdx = self.model('486dx')
        self.assertEqual(set(dxf) - set(sx), {self.build.DX_READ_CACHE})
        self.assertTrue(set(sx) <= set(dxf))
        self.assertNotIn(b"fes_i486dx_read_cache", sx["pc386_system.sv"])
        self.assertNotIn('pc386_presenter.sv', sx)
        self.assertNotIn('pc386_presenter.sv', dxf)
        for name in sx:
            if name not in ('pc386_machine.sv', 'pc386_system.sv'):
                self.assertEqual(sx[name], dxf[name], name)
        self.assertEqual(set(pdx) - set(psx), {'X87_PRESENT'})

    def test_each_model_records_its_identity(self):
        sx, ddx = self.build.record_parameters(ROOT, '486sx'), self.build.record_parameters(ROOT, '486dx')
        self.assertEqual((sx['x87_present'], 'cpu' in sx), (False, False))
        self.assertEqual((ddx['x87_present'], ddx['cpu']), (True, 'fes_i486dx_cpu'))
        self.assertTrue(sx['presenter_removed'])
        self.assertTrue(ddx['presenter_removed'])
        self.assertNotIn('loaded_rearm_cycles', sx)
        self.assertNotIn('loaded_rearm_cycles', ddx)
        self.assertEqual(json.loads(ddx['native_capture']), self.build.capture_parameters('486dx'))

    def calls(self, model):
        """What the board's own path (machine/board.py component_files) hands the elaboration for a model."""
        seen = []
        real = self.build.machine_netlist
        self.build.machine_netlist = lambda sources, files, model=None, cpu=None: (
            seen.append((model, files['pc386_system.sv'], files.get('pc386_presenter.sv'), cpu)) or (b'', {}))
        try:
            files, derived, _ = self.build.board.component_files(self.build, self.sources, model=model)
        finally:
            self.build.machine_netlist = real
        guard = 'fes_hps_ddr_guard.v'
        self.assertIn(b"reads_owed <= 12'd0; finishing <= 1'b0;", files[guard])
        self.assertEqual(derived[guard]['derived_sha256'], self.build.board.sha(files[guard]))
        return seen, derived

    def test_the_board_builds_the_dx_for_486dx(self):
        [(model, system, presenter, cpu)], derived = self.calls('486dx')
        self.assertEqual(model, '486dx')
        self.assertIn(b'fes_i486dx_cpu #(', system)
        self.assertIsNotNone(cpu)
        self.assertIsNone(presenter)
        self.assertNotIn('pc386_presenter.sv', derived)
        [(model, system, presenter, cpu)], derived = self.calls('486sx')
        self.assertEqual(model, '486sx')
        self.assertIn(b'fes_i386_cpu #(', system)
        self.assertIsNone(cpu)
        self.assertIsNone(presenter)
        self.assertNotIn('pc386_presenter.sv', derived)

    def test_mlab_to_m20k_scope(self):
        guard_attr = b'(* ramstyle = "M20K" *) reg [DATA_W-1:0] command_writedata [0:1];'
        with mock.patch.object(self.build, 'machine_netlist', return_value=(b'', {})):
            dx_files, dx_derived = self.build.component_files(self.sources, '486dx')
            sx_files, sx_derived = self.build.component_files(self.sources, '486sx')
            pcp5_files, pcp5_derived = self.build.component_files(self.sources, '486dx', mlab_to_m20k=False)
        self.assertIn('pc386_ram.sv', dx_derived)
        self.assertIn(guard_attr, dx_files['fes_hps_ddr_guard.v'])
        self.assertNotIn('pc386_ram.sv', sx_derived)
        self.assertNotIn(b'ramstyle = "M20K"', sx_files['fes_hps_ddr_guard.v'])
        self.assertNotIn('pc386_ram.sv', pcp5_derived)
        self.assertNotIn(b'ramstyle = "M20K"', pcp5_files['fes_hps_ddr_guard.v'])

    def test_a_dx_is_never_elaborated_as_the_sx_nor_an_unknown_model_as_either(self):
        with self.assertRaisesRegex(ValueError, 'only it'):
            self.build.machine_netlist(self.sources, {}, '486dx', None)
        with self.assertRaisesRegex(ValueError, 'only it'):
            self.build.machine_netlist(self.sources, {}, '486sx', b'module x; endmodule')
        for call in (self.build.machine_parameters, self.build.model_clock, lambda m: self.build.elaboration(self.sources, m)):
            with self.assertRaises(ValueError):
                call('486dx2')


@unittest.skipUnless(shutil.which('verilator'), 'Verilator is required to elaborate the DE25 system bench')
class De25SystemBenchTest(unittest.TestCase):
    """boards/de25nano/pc386/sim.py, the DE25 system bench, elaborates the machine the DE25 producer
    (pc386/build.py) builds: the bench's own sim.verilate arguments, elaborated only, with no firmware build
    and no C++ build."""

    def bench_call(self, work, model):
        """The bench module and its sim.verilate arguments by name for a model, its derived sources written under
        work."""
        bench = load_bench()
        calls = []
        with mock.patch.object(bench.sim, 'OUTPUT', work), \
                mock.patch.object(bench.sim.firmware, 'images', return_value=None), \
                mock.patch.object(bench.sim.firmware, 'write_rom_hex', return_value=work / 'pc386-rom.hex'), \
                mock.patch.object(bench.sim, 'verilate', autospec=True,
                                  side_effect=lambda *args, **kwargs: calls.append((args, kwargs))):
            bench.system_testbench(SimpleNamespace(download=False, jobs=1, verilator='verilator', model=model))
        self.assertEqual(len(calls), 1)
        call = inspect.signature(bench.sim.verilate).bind(*calls[0][0], **calls[0][1])
        call.apply_defaults()
        return bench, call.arguments

    def elaborate(self, model):
        """pc386_system's numeric parameters and the module names the bench's own call elaborates for a model."""
        with tempfile.TemporaryDirectory() as work:
            work = Path(work)
            bench, call = self.bench_call(work, model)
            self.assertEqual([path for path in call['rtl'] if path.name == 'pc386_presenter.sv'], [])
            self.assertEqual([path for path in call['rtl'] if path.name == 'pc386_snapshot.sv'], [])
            ast_path = work / 'bench.json'
            # The bench's top, flags, sources, -G parameters and defines, elaborated only: -Wno-fatal leaves
            # lint to the bench's build, and a -G parameter the top does not declare is still an error.
            command = ['verilator', '--json-only', '--json-only-output', str(ast_path), '-Wno-fatal', '--top-module', call['top'],
                       *call['flags'],
                       *(f'-I{bench.sim.COMMON / path}' for path in ('vendor/kf8259', 'vendor/kf8253', 'generated')),
                       *(f'-I{path}' for path in call['include']),
                       *(f'-G{name}={value}' for name, value in call['parameters'].items()),
                       *(f'-D{name}' for name in call['defines']), *map(str, call['rtl'])]
            result = subprocess.run(command, cwd=bench.ROOT, capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout[-2000:] + result.stderr[-2000:])
            modules = elaborated(ast_path)
        self.assertEqual(len(modules['pc386_system']), 1)
        return modules['pc386_system'][0], set(modules)

    def test_the_bench_elaborates_each_models_identity_and_cpu(self):
        producer = load('boards/de25nano/pc386/build.py', 'test_de25_pc386_build')
        forks = {Path(fork).stem for fork, _ in dx.FORKS.values()}
        integer = {dx.UPSTREAM_TOP, *(Path(upstream).stem for upstream in dx.FORKS)}
        for model in producer.MODELS:
            with self.subTest(model):
                # pc386_system's parameters the producer sets beyond its guest rates: the CPU identity and, for
                # the 486DX, the 387; the 486SX's X87_PRESENT is pc386_system's own 0.
                # The status ring is the bench's own: on, since system_tb checks it. The producer leaves it off.
                self.assertEqual(producer.machine_parameters(model)['STATUS_RING'], 0)
                identity = {name: value for name, value in producer.machine_parameters(model).items()
                            if name not in producer.guest_rates(model) and name != 'STATUS_RING'}
                identity.setdefault('X87_PRESENT', 0)
                system, modules = self.elaborate(model)
                self.assertEqual(system.get('STATUS_RING'), 1)
                for name, value in identity.items():
                    self.assertEqual(system.get(name), value, name)
                # Its guest rates are the model's own, as the producer synthesizes them, not the DE10's.
                for name, value in producer.guest_rates(model).items():
                    self.assertEqual(system.get(name), value, name)
                if model == producer.DX_MODEL:
                    self.assertEqual(identity['X87_PRESENT'], 1)
                    # The DX's CPU and its two-way L1s, and none of the integer core's.
                    self.assertLessEqual({dx.TOP, *forks}, modules)
                    self.assertFalse(integer & modules)
                else:
                    self.assertLessEqual(integer, modules)
                    self.assertFalse({dx.TOP, *forks} & modules)

class De25SystemBenchClockTest(unittest.TestCase):
    """The DE25 system bench runs system_tb at the model's own machine clock, not the DE10's 61.44 MHz."""

    def test_system_tb_gets_each_models_clock(self):
        bench = load_bench()
        producer = load('boards/de25nano/pc386/build.py', 'test_de25_pc386_build_clock')
        from scripts import pc386_quartus
        shared = pc386_quartus.SYSTEM_CLOCK_HZ
        seen = {}
        for model in producer.MODELS:
            with self.subTest(model):
                args = SimpleNamespace(model=model)
                with mock.patch.object(bench.sim, 'run_system',
                                       side_effect=lambda args, **kwargs: seen.setdefault(
                                           model, pc386_quartus.SYSTEM_CLOCK_HZ)) as run_system:
                    bench.run_at_model_clock(args)
                run_system.assert_called_once_with(args, expect_floppy=True, expect_crc=False)
                self.assertEqual(seen[model], producer.model_clock(model)['hz'])
                self.assertEqual(pc386_quartus.SYSTEM_CLOCK_HZ, shared)  # restored


if __name__ == '__main__':
    unittest.main()
