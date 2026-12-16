"""DMA controller 2 of the pc386 AT core is an active WORD_ADDRESS fes_dma8237 servicing SB16 ch 5."""
from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import pc386_quartus as producer  # noqa: E402
from scripts import sim_fes_pc386 as sim  # noqa: E402

RTL = ROOT / 'cores/fes-pc386/rtl'


class Dma2Sb16Tests(unittest.TestCase):
    def test_at_core_instantiates_two_full_dma8237_controllers(self):
        source = (RTL / 'pc386_at_core.sv').read_text()
        self.assertEqual(source.count('fes_dma8237 #('), 2)
        self.assertIn('.WORD_ADDRESS(1)', source)
        self.assertIn('dma2 (', source)
        self.assertNotIn('pc386_dma2_registers', source)

    def test_dma2_registers_module_and_source_lists_are_removed(self):
        self.assertFalse((RTL / 'pc386_dma2_registers.sv').exists())
        self.assertNotIn('cores/fes-pc386/rtl/pc386_dma2_registers.sv', producer.MACHINE_SOURCES)
        self.assertNotIn(RTL / 'pc386_dma2_registers.sv', sim.AT_RTL)
        self.assertNotIn(RTL / 'pc386_dma2_registers.sv', sim.MACHINE_RTL)
        board = ROOT / 'boards/de25nano/pc386'
        self.assertFalse((board / 'pc386_dma2_registers.sv').exists())
        for name in ('derive.py', 'build.py', 'sim.py'):
            text = (board / name).read_text()
            self.assertNotIn('pc386_dma2_registers', text)


if __name__ == '__main__':
    unittest.main()
