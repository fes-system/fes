import contextlib
import io
import json
from pathlib import Path
import shutil
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts import check_de25_combined_receipt as receipt_check


class CombinedReceiptTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        for name in [*receipt_check.current(receipt_check.ROOT), "scripts/test_policy.py"]:
            (self.root / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(receipt_check.ROOT / name, self.root / name)
        self.receipt = self.root / receipt_check.RECEIPT
        self.receipt.parent.mkdir(parents=True, exist_ok=True)
        self.write(receipt_check.current(self.root))

    def write(self, sources, status="passed"):
        self.receipt.write_text(json.dumps(dict(status=status, test_runtime_source_sha256=sources)))

    def check(self):
        errors = io.StringIO()
        with contextlib.redirect_stderr(errors), contextlib.redirect_stdout(io.StringIO()):
            return receipt_check.main(self.root), errors.getvalue()

    def test_a_matching_receipt_passes(self):
        self.assertEqual(self.check(), (0, ""))

    def test_a_changed_runtime_header_is_named(self):
        name = "sources/libmister-runtime/src/native/hardware.hpp"
        with (self.root / name).open("a") as header:
            header.write("// changed\n")
        code, errors = self.check()
        self.assertEqual(code, 1)
        self.assertIn(name, errors)
        self.assertEqual(len(errors.splitlines()), 1)

    def test_a_source_missing_from_the_receipt_or_a_failed_proof_is_refused(self):
        sources = receipt_check.current(self.root)
        self.write(sources, status="failed")
        self.assertEqual(self.check()[0], 1)
        del sources["sources/libmister-runtime/include/libmister-runtime/runtime.h"]
        self.write(sources)
        self.assertEqual(self.check()[0], 1)


if __name__ == "__main__":
    unittest.main()
