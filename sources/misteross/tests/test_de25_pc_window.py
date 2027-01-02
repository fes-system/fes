"""The DE25 pc386 and PC/XT take their guest memory from the HPS window on every model."""
from pathlib import Path
import unittest

from boards.de25nano.machine import board

ROOT = Path(__file__).resolve().parents[1]


class PcWindowTests(unittest.TestCase):
    def test_the_machines_enable_the_window_unconditionally(self):
        for name, model in (('pc386', '486sx'), ('pcxt', 'xt')):
            with self.subTest(machine=name):
                path = ROOT / f'boards/de25nano/{name}/build.py'
                self.assertIn('\nWINDOW = True\n', path.read_text())
                self.assertTrue(board.has_window(board.load(path, f'de25_window_{name}'), model))


if __name__ == '__main__':
    unittest.main()
