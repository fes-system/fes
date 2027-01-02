"""A DE25 machine whose build ID is written after its fit (machine/board.py BUILD_ID_ROM)."""
import importlib.util
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from types import SimpleNamespace
import unittest

from scripts import build_id_rom as rom

ROOT = Path(__file__).resolve().parents[1]
DE25 = ROOT / "boards/de25nano"
BUILD_ID = "00112233445566778899aabbccddeeff"
ROW = "; {} ; M20K ; Simple Dual Port ; fes-build-id.mif ;\n"
FIT = "; Fitter RAM Summary ;\n" + ROW.format("machine") + ROW.format("scanout")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(DE25 / "machine/board.py", "test_build_id_board")
hps = load(DE25 / "hps/build.py", "test_build_id_hps")
SPEC = SimpleNamespace(BUILD_ID_ROM=True)


class ScanoutTests(unittest.TestCase):
    def setUp(self):
        self.source = (DE25 / "scanout/fes_de25_min_scanout.v").read_bytes()

    def test_only_the_readback_changes(self):
        before = self.source.decode()
        after = board.build_id_rom_scanout(self.source).decode()
        self.assertNotIn("BUILD_ID[", after)
        self.assertEqual(after.count("fes_build_id_rom #"), 1)
        ports = "output reg  [31:0]  readdata = 32'd0,"
        kept = [line for line in before.splitlines() if "readdata <= " not in line and ports not in line]
        self.assertEqual([line for line in after.splitlines() if line in kept], kept)
        with self.assertRaisesRegex(ValueError, "readback changed"):
            board.build_id_rom_scanout(self.source.replace(b"BUILD_ID[31:0]", b"32'd0"))

    @unittest.skipUnless(shutil.which("verilator"), "verilator is not installed")
    def test_the_derived_scanout_reads_the_id(self):
        sim = ROOT / "cores/fes-common/sim/build_id_rom"
        header = (DE25 / "scanout/generated/fes_de25_scanout.vh").read_text()
        identity = re.search(r"`define FES_DE25_SCANOUT_IDENTITY 32'h([0-9a-f]{8})", header)[1]
        with tempfile.TemporaryDirectory() as work:
            path = Path(work) / "fes_de25_min_scanout.v"
            path.write_bytes(board.build_id_rom_scanout(self.source))
            subprocess.run(["verilator", "--cc", "--exe", "--build", "-Wno-fatal", "-Wno-lint", "-Wno-MULTIDRIVEN",
                            "--top-module", "fes_de25_min_scanout", f"-I{DE25 / 'scanout'}", "--Mdir", work,
                            str(path), str(ROOT / rom.RTL), str(sim / "altera_rom.sv"), str(sim / "scanout_tb.cpp")],
                           check=True, capture_output=True, text=True)
            words = re.findall(r" : ([0-9a-f]{8});", rom.mif(BUILD_ID))
            (Path(work) / rom.MIF).write_text("\n".join(words) + "\n")
            result = subprocess.run([str(Path(work) / "Vfes_de25_min_scanout"), BUILD_ID, identity], cwd=work,
                                    capture_output=True, text=True)
            self.assertEqual((result.returncode, result.stdout), (0, "PASS\n"), result.stderr)


class StampTests(unittest.TestCase):
    def stamp(self, *, fit=FIT, assemble=True):
        calls = []
        with tempfile.TemporaryDirectory() as work:
            directory = Path(work)
            project, reports = directory / "project", directory / "project/output_files"
            reports.mkdir(parents=True)
            rom.write(project, rom.PLACEHOLDER)
            artifact = reports / "golden_top.sof"
            artifact.write_bytes(b"placeholder")
            (reports / "golden_top.fit.rpt").write_text(fit)
            (directory / "inputs.json").write_text(json.dumps({board.RECORD: {"build_id": BUILD_ID}}))
            (directory / "build.json").write_text(json.dumps({"sha256": "old", "report_sha256": {}, "kept": 1}))

            def run_logged(command, where, log):
                self.assertEqual((where / rom.MIF).read_text(), rom.mif(BUILD_ID))
                calls.append((Path(command[0]).name, log.name))
                if command[0].endswith("quartus_asm") and assemble:
                    artifact.write_bytes(BUILD_ID.encode())
                    (reports / "golden_top.asm.rpt").write_text("assembled")
            fake = SimpleNamespace(PROJECT=hps.PROJECT, digest=hps.digest, run_logged=run_logged,
                                   compile_project=lambda *_: artifact)
            self.assertEqual(board.compile_project(SPEC, directory, fake, Path("/q/bin/quartus_sh")), artifact)
            record = json.loads((directory / "build.json").read_text())
            self.assertEqual(record["sha256"], hps.digest(artifact))
        return calls, record

    def test_the_id_is_written_after_the_fit(self):
        calls, record = self.stamp()
        self.assertEqual(calls, [("quartus_cdb", "build-id-update.log"), ("quartus_asm", "build-id-assemble.log")])
        self.assertEqual(record["kept"], 1)
        self.assertEqual(set(record["report_sha256"]),
                         {"output_files/golden_top.fit.rpt", "output_files/golden_top.asm.rpt"})
        self.assertEqual((record["build_id_memory"]["build_id"], record["build_id_memory"]["fitted"]),
                         (BUILD_ID, rom.PLACEHOLDER))

    def test_a_trimmed_memory_or_unchanged_file_is_refused(self):
        with self.assertRaisesRegex(ValueError, "1 build ID memories, not 2"):
            self.stamp(fit="; Fitter RAM Summary ;\n" + ROW.format("machine"))
        with self.assertRaisesRegex(ValueError, "placeholder build ID"):
            self.stamp(assemble=False)

    def test_other_machines_keep_their_id_in_logic(self):
        self.assertIsNone(board.build_id_rom(SimpleNamespace()))

    def test_every_p5_fit_gets_its_id(self):
        # The P5 diagnostics fit through fit_shell.py, not compile_board().
        source = (DE25 / "pcp5/fit_shell.py").read_text()
        self.assertIn("pc.board.compile_project(pc, directory, hps, tool)", source)
        self.assertNotIn("hps.compile_project(", source)


if __name__ == "__main__":
    unittest.main()
