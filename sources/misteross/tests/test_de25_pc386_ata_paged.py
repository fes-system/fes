"""DE25 demand-paged 2 GiB ATA RTL derivation and Verilator simulation tests."""
from pathlib import Path
import importlib.util
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
PC386 = ROOT / 'boards/de25nano/pc386'


def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class De25AtaPagedTests(unittest.TestCase):
    def test_derivations_and_package_manifest_declare_paged_ata(self):
        derive = load(PC386 / 'derive.py', 'test_ata_paged_derive')
        storage, _ = derive.retarget_storage((ROOT / 'cores/fes-common/rtl/fes_computer_storage.v').read_bytes())
        ata, _ = derive.retarget_ata((ROOT / 'cores/fes-pc386/rtl/pc386_ata.sv').read_bytes())
        rtc, _ = derive.retarget_rtc((ROOT / 'cores/fes-pc386/rtl/pc386_rtc.sv').read_bytes())
        at_core, _ = derive.retarget_at_core((ROOT / 'cores/fes-pc386/rtl/pc386_at_core.sv').read_bytes())
        machine, _ = derive.retarget_machine((ROOT / 'cores/fes-pc386/rtl/pc386_machine.sv').read_bytes())
        system, _ = derive.retarget_system((ROOT / 'cores/fes-pc386/rtl/pc386_system.sv').read_bytes())

        self.assertIn(b'FES_DE25_ATA_PAGED_MAX_BYTES', storage)
        self.assertIn(b'FES_DE25_ATA_PAGED_MAX_SECTORS', storage)
        self.assertIn(b'disk_translation', storage)
        self.assertIn(b'output reg [33:0] disk_address', ata)
        self.assertIn(b'{fetch_lba, fetch_word}', ata)
        self.assertNotIn(b'pc386_ram #(.WIDTH(16), .DEPTH(128)) dirty', ata)
        self.assertIn(b'disk_translation', rtc)
        self.assertIn(b'output wire [33:0] disk_address', at_core)
        self.assertIn(b'output wire [33:0] disk_address', machine)
        self.assertIn(b'pc386_de25_ata_paged disk', system)
        self.assertIn(b'ENABLE_PC_FLOPPY(1)', system)
        self.assertIn(b'pc386_floppy_media floppy_media', system)
        self.assertIn(b'FLOPPY_TYPES', system)
        self.assertIn(b'&& !(|floppy_verify)', system)

        from boards.de25nano.producers import build_pc386_package as producer
        self.assertIn(('fes.fabric.de25-ata-paged', 1, 0), producer.MACHINE.interfaces)
        self.assertIn(('fes.media.pc-floppy', 1, 0), producer.MACHINE.interfaces)

    def test_verilator_2gib_ata_paged_and_cmos_translation(self):
        verilator = shutil.which('verilator')
        if not verilator:
            self.skipTest('verilator not installed')
        derive = load(PC386 / 'derive.py', 'test_ata_paged_sim_derive')
        with tempfile.TemporaryDirectory(prefix='de25-ata-paged-') as tmp:
            work = Path(tmp) / 'rtl'
            work.mkdir(parents=True)
            derived_storage = work / 'fes_computer_storage.v'
            derived_ata = work / 'pc386_ata.sv'
            derived_rtc = work / 'pc386_rtc.sv'
            derived_storage.write_bytes(derive.retarget_storage(
                (ROOT / 'cores/fes-common/rtl/fes_computer_storage.v').read_bytes())[0])
            derived_ata.write_bytes(derive.retarget_ata(
                (ROOT / 'cores/fes-pc386/rtl/pc386_ata.sv').read_bytes())[0])
            derived_rtc.write_bytes(derive.retarget_rtc(
                (ROOT / 'cores/fes-pc386/rtl/pc386_rtc.sv').read_bytes())[0])
            waivers = Path(tmp) / 'waivers.vlt'
            waivers.write_text(
                '`verilator_config\n'
                'lint_off -file "*/pc386_ram.sv"\n'
                'lint_off -file "*/pc386_rtc.sv"\n'
            )
            obj = Path(tmp) / 'obj'
            cmd = [
                verilator, '--cc', '--exe', '--build', '-Wall', '-Wno-TIMESCALEMOD',
                '--Mdir', str(obj), '--top-module', 'ata_paged_tb',
                f'-I{ROOT / "cores/fes-common/generated"}',
                f"-I{ROOT / 'boards/de25nano/shared-rtl/generated'}",
                str(waivers),
                str(derived_storage),
                str(derived_ata),
                str(derived_rtc),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(PC386 / 'pc386_de25_ata_paged.sv'),
                str(PC386 / 'sim/ata_paged_tb.sv'),
                str(PC386 / 'sim/ata_paged_tb.cpp'),
            ]
            build = subprocess.run(cmd, capture_output=True, text=True)
            if build.returncode != 0:
                self.fail(f'verilator failed:\n{build.stdout}\n{build.stderr}')
            res = subprocess.run([str(obj / 'Vata_paged_tb')], capture_output=True, text=True)
            if res.returncode != 0:
                self.fail(f'ata_paged_tb failed:\n{res.stdout}\n{res.stderr}')
            self.assertIn('PASS ata_paged_tb', res.stdout)


if __name__ == '__main__':
    unittest.main()
