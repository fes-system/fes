"""Kit software ships a licence text for every licence a port may carry (ADR 0011)."""
import importlib.util
from pathlib import Path
import shutil
import sys
import tempfile
import tomllib
import unittest

ROOT = Path(__file__).resolve().parents[1]
FOGCAST = ROOT / "sources/FogCast"


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


sys.path.insert(0, str(ROOT / "image/scripts"))
assembly = load("kit_software_assembly_texts", ROOT / "image/scripts/kit-software.py")
port_licenses = load("port_licenses_texts", ROOT / "sources/misteross/scripts/port_licenses.py")


class LicenceTextTests(unittest.TestCase):
    def test_every_allowed_port_licence_has_a_text(self):
        index = tomllib.loads((FOGCAST / assembly.SPDX_SOURCE / "index.toml").read_text())
        self.assertEqual(set(index["texts"]), set(port_licenses.ALLOWED))
        self.assertIn(port_licenses.SHELL_LICENSE, index["texts"])

    def test_committed_texts_pass_the_bundle_check(self):
        root = assembly.spdx_texts(FOGCAST)
        self.assertTrue(assembly.same_tree(root, root))

    def test_unlisted_or_missing_texts_are_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            copy = Path(tmp) / assembly.SPDX_SOURCE
            shutil.copytree(FOGCAST / assembly.SPDX_SOURCE, copy)
            (copy / "extra.txt").write_text("x")
            with self.assertRaisesRegex(ValueError, "differ"):
                assembly.spdx_texts(tmp)
            (copy / "extra.txt").unlink()
            (copy / "MIT.txt").unlink()
            with self.assertRaisesRegex(ValueError, "differ"):
                assembly.spdx_texts(tmp)


if __name__ == "__main__":
    unittest.main()
