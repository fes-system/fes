"""DE25 PC/XT derivation guards, standard-shell simulation and Quartus lookup."""
import unittest

from boards.de25nano.producers import build_pcxt_package as pcxt
from tests.test_de25_async_inputs import AsyncInputFixture
from tests import test_de25_quartus_tools as quartus_tools, test_de25nano_machines as machines

PCXTDerivations = machines.suite("de25_pcxt_build_tests", "pcxt")


class PCXTMachineTests(machines.MachineSimulation, unittest.TestCase):
    @unittest.skipUnless(machines.TOOLS, "requires Verilator and C++")
    def test_pcxt_on_the_standard_shell(self):
        self.simulate("pcxt", 3600)

    def test_pcxt_run_phase_reports_timing_and_reaps_child_on_sigterm(self):
        self.check_run_phase("pcxt")


class PCXTQuartusToolLookupTests(quartus_tools.QuartusToolLookupTests):
    producers = (pcxt,)


class PCXTAsyncInputTests(AsyncInputFixture):
    def test_the_pcxt_accepts_only_its_own_recipe(self):
        self.check_own_recipe(('fes.pcxt-dos', 'pcxt'))


if __name__ == "__main__":
    unittest.main()
