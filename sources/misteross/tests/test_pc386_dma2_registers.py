"""DMA controller 2 of the pc386 AT core is its register file on every board; no board derives it."""
from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import pc386_quartus as producer  # noqa: E402
from scripts import sim_fes_pc386 as sim  # noqa: E402

RTL = ROOT / 'cores/fes-pc386/rtl'


class Dma2RegistersTests(unittest.TestCase):
    def test_the_at_core_has_one_full_controller_and_the_register_file(self):
        source = (RTL / 'pc386_at_core.sv').read_text()
        self.assertEqual(source.count('pc386_dma2_registers dma2 ('), 1)
        self.assertEqual(source.count('fes_dma8237 #('), 1)  # controller 1
        self.assertNotIn('WORD_ADDRESS', source)
        for name in ('dma2_hold', 'dma2_valid', 'dma2_done', 'page_second'):
            self.assertNotIn(name, source)

    def test_the_module_states_its_limit(self):
        module = (RTL / 'pc386_dma2_registers.sv').read_text()
        self.assertIn('module pc386_dma2_registers', module)
        self.assertIn('channels 4-7', module)

    def test_every_source_list_carries_the_module(self):
        self.assertIn('cores/fes-pc386/rtl/pc386_dma2_registers.sv', producer.MACHINE_SOURCES)
        self.assertIn(RTL / 'pc386_dma2_registers.sv', sim.AT_RTL)
        self.assertIn(RTL / 'pc386_dma2_registers.sv', sim.MACHINE_RTL)

    def test_the_de25_no_longer_derives_dma2(self):
        board = ROOT / 'boards/de25nano/pc386'
        self.assertFalse((board / 'pc386_dma2_registers.sv').exists())
        for name in ('derive.py', 'build.py', 'sim.py'):
            text = (board / name).read_text()
            self.assertNotIn('AT_DMA2', text)
            self.assertNotIn('pc386_dma2_registers', text)


if __name__ == '__main__':
    unittest.main()
