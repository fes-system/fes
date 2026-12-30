"""The CD-i family's own checks of its fes/core.toml row (ADR 0013).

This file moves with the family. fes's tests check the registry and recipe
mechanisms on cores that stay in fes; what is true only of the CD-i is checked
here, in fes's tree or in an assembled family tree.
"""
from pathlib import Path
import tomllib
import unittest

from boards.de25nano.scanout import async_inputs, machine_findings
from scripts import core_family

FES = Path(__file__).resolve().parents[3]
FAMILY = 'sources/misteross/cores/fes-cdi/fes/core.toml'
PRODUCER = 'boards/de25nano/producers/build_cdi_package.py'


class CdiFamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / 'config/core-recipes.toml').read_text())

    def test_the_row_comes_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry['families'])
        self.assertFalse(any(row['core_id'] == 'fes.cdi' for row in registry['recipes']))
        [row] = [row for row in core_family.recipes(registry, FES) if row['core_id'] == 'fes.cdi']
        self.assertEqual((row['board'], row['front_end'], row['producer_script']),
                         ('de25-nano', 'quartus-pro', PRODUCER))
        self.assertEqual(row['quartus']['seeds'], [1])  # the producer's default, which the sealer uses
        self.assertEqual(core_family.simulations(registry, FES)['cdi'],
                         {'full': ('sim-fes-cdi', 'sim-fes-de25-cdi')})

    def test_review_tables_come_from_the_family_file(self):
        self.assertNotIn('fes.cdi', machine_findings.TABLES)
        self.assertEqual(machine_findings.table_path('fes.cdi'), 'boards/de25nano/cdi/signoff_bases.py')
        self.assertEqual(async_inputs._family_selection('fes.cdi'), ('computer', PRODUCER))


if __name__ == '__main__':
    unittest.main()
