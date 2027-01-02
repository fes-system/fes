"""Every DE25 producer finds the board's Quartus tools, wherever its builder lives.

The install below is a set of marker scripts, not Quartus.
"""
import dataclasses
import hashlib
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from boards.de25nano.producers import build_menu_package as menu, build_ramtest_package as ramtest
from scripts import quartus_tools

ROOT = Path(__file__).resolve().parents[1]
VERSION = 'Version 26.3.0 Build 114 10/14/2026 SC Pro Edition'
TOOLS = {'quartus': 'quartus/bin/quartus_sh', 'qsys': 'qsys/bin/qsys-script',
         'ipgenerate': 'quartus/bin/quartus_ipgenerate', 'pfg': 'quartus/bin/quartus_pfg'}


class QuartusToolLookupTests(unittest.TestCase):
    producers = (menu, ramtest)  # a core family runs this over its own producer

    def test_producers_authenticate_the_selected_install(self):
        with tempfile.TemporaryDirectory() as temp:
            install = Path(temp).resolve()
            expected = {name: install / path for name, path in TOOLS.items()}
            for name, path in expected.items():
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text('#!/bin/sh\n' + (f'echo "{VERSION}"\n' if name == 'quartus' else 'exit 0\n'))
                path.chmod(0o700)
            digest = hashlib.sha256(expected['quartus'].read_bytes()).hexdigest()
            load_lock = quartus_tools.load_quartus_lock

            def fake_lock(*args):
                return dataclasses.replace(load_lock(*args), quartus_sh_sha256=digest)

            with mock.patch.dict(os.environ, {'QUARTUS_ROOTDIR': str(install)}), \
                    mock.patch.object(quartus_tools, 'load_quartus_lock', side_effect=fake_lock):
                for producer in self.producers:
                    with self.subTest(producer=producer.RECIPE):
                        tools = producer._authenticate_tools(ROOT)
                        self.assertEqual({name: tool.path for name, tool in tools.items()}, expected)
                        for tool in tools.values():
                            self.assertTrue(tool.identity.startswith(VERSION + ' sha256:'), tool.identity)


if __name__ == '__main__':
    unittest.main()
