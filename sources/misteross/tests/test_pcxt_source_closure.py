"""The PC/XT Quartus producer captures the complete core and board."""
import unittest

from scripts import build_fes_pcxt_quartus as producer
from tests.test_source_closure import ROOT, covered


class PcxtSourceClosureTests(unittest.TestCase):
    def test_pcxt_quartus_captures_the_complete_core_and_board_inputs(self):
        roots = producer.source_roots(ROOT)
        for path in producer.board.input_paths(ROOT):
            self.assertTrue(covered(str(path), roots), path)
        self.assertIn('cores/fes-pcxt', roots)
        self.assertIn(producer.RECIPE, roots)


if __name__ == '__main__':
    unittest.main()
