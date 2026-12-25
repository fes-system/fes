import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts/powerboat'))
import de25_sw_base


class BaseSelection(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        for name, patch in (('managed-factory-old', 'a'), ('managed-factory-new', 'b')):
            self.write(f'bases/{name}/kernel/kernel-build.json', {'suppliers': {'patch_sha256': patch}})
        self.write('bases/managed-factory-old.README.json', {})

    def write(self, name, value):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(value))

    def pick(self, patch):
        self.write('head/image/kernel/de25-platform/source.json', {'patch_sha256': patch})
        return de25_sw_base.select(self.root / 'head', self.root / 'bases').name

    def test_each_head_gets_the_base_with_its_own_kernel(self):
        self.assertEqual(self.pick('a'), 'managed-factory-old')
        self.assertEqual(self.pick('b'), 'managed-factory-new')

    def test_a_head_with_another_kernel_is_refused(self):
        with self.assertRaises(ValueError) as refused:
            self.pick('c')
        self.assertIn('source.json sha256 ', str(refused.exception))
        self.assertIn('patch_sha256 c;', str(refused.exception))
        self.assertIn('managed-factory-new, managed-factory-old', str(refused.exception))


if __name__ == '__main__':
    unittest.main()
