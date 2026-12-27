"""What the DE25 client proof reads is what a pull request is checked against.

`make sim-fes-de25-combined` runs the proof itself.
"""
import importlib.util
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]
MISTEROSS = ROOT / "sources/misteross"
HERE = MISTEROSS / "boards/de25nano/reference-computer"
RUNTIME = ROOT / "sources/libmister-runtime"


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


proof = load(HERE / "proof.py", "reference_computer_proof")
policy = load(ROOT / "scripts/test_policy.py", "reference_computer_policy")


class ReferenceComputerProofTests(unittest.TestCase):
    def test_zero_build_identity_is_rejected_before_any_output(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "proof"
            result = subprocess.run([sys.executable, HERE / "proof.py", "--native-only", "--output", output,
                                     "--build-id", "0" * 32], capture_output=True, text=True, timeout=30)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("not zero", result.stderr)
            self.assertFalse(output.exists())

    def test_pull_requests_run_the_proof_for_every_rtl_source(self):
        """Except the shared units with benches of their own."""
        own_bench = ("sources/misteross/cores/fes-common/rtl/z80/",
                     "sources/misteross/cores/fes-ramtest/rtl/ram_font.v")
        for path in (*proof.RTL, proof.COMPUTER, *proof.RUNTIME_SOURCES):
            relative = path.relative_to(ROOT).as_posix()
            with self.subTest(path=relative):
                self.assertTrue(path.is_file())
                self.assertNotEqual(policy.de25_combined_proof_captures(relative), relative.startswith(own_bench))

    @unittest.skipUnless(shutil.which("c++"), "requires a C++ compiler")
    def test_captured_runtime_headers_are_the_client_include_closure(self):
        """scripts/test_policy.py declares the runtime headers the client
        compiles, no more. Ask the compiler, so the list follows every #include.
        """
        found = set()
        for unit in (HERE / "cosim/client.cpp", *proof.RUNTIME_SOURCES):
            output = subprocess.run(
                ["c++", "-std=c++14", "-MM", "-MG", "-I" + str(RUNTIME / "src"),
                 "-I" + str(RUNTIME / "include"), str(unit)],
                cwd=ROOT, capture_output=True, text=True, check=True).stdout
            for token in output.replace("\\\n", " ").split()[1:]:
                path = (ROOT / token).resolve()
                if path.is_relative_to(RUNTIME) and path.suffix in (".h", ".hpp"):
                    found.add(path.relative_to(ROOT).as_posix())
        declared = {*policy.DE25_COMBINED_PROOF_RUNTIME_HEADERS,
                    "sources/libmister-runtime/include/libmister-runtime/runtime.h"}
        self.assertEqual(declared, found)


if __name__ == "__main__":
    unittest.main()
