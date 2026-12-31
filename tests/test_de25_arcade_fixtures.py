import ast
import hashlib
import os
from pathlib import Path
import sys
import tempfile
import textwrap
import unittest
from unittest import mock
import xml.etree.ElementTree as ET

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts/powerboat'))
import de25_arcade_fixtures as fixtures
import de25_hil_games as hil_games


class ArcadeFixturesTest(unittest.TestCase):
    def test_stage_each_synthetic_game_without_external_media(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = hil_games.stage({'cores': {}}, list(fixtures.TITLES), root / 'out',
                                     root / 'missing-games', root / 'missing-bios')
            for entry in config['libraries']:
                core = 'mister.' + entry['id'].removeprefix('smoke-')
                self.assertEqual(entry['system'], 'arcade')
                self.assertEqual((Path(entry['root']) / (fixtures.TITLES[core] + '.mra')).read_text(),
                                 fixtures.diagnostic(core))
            self.assertEqual(len(config['libraries']), len(fixtures.TITLES))

    def test_exact_original_diagnostics(self):
        expected = {
            'mister.sprint1': (10528, '56f6de049dc3857c4d122c7d947df78e212a9009f8c43cbfe2e9a080c6023367'),
            'mister.sprint2': (10528, '56f6de049dc3857c4d122c7d947df78e212a9009f8c43cbfe2e9a080c6023367'),
            'mister.ultratank': (14080, '04bb2aa0d53d7195b429c7df22870054a18714a8cc80e03149b10cee21217b5c'),
            'mister.solomonskey': (266240, 'b0d092c700c5044e88a515d4fc3258ecd6f4839de54e3ff98795afd4d65a051b'),
        }
        for core, (length, sha) in expected.items():
            with self.subTest(core=core):
                root = ET.fromstring(fixtures.diagnostic(core))
                self.assertEqual(root.findtext('name'), fixtures.TITLES[core])
                self.assertEqual(root.findtext('rbf'), core.removeprefix('mister.'))
                rom = root.find('rom')
                self.assertEqual(rom.attrib['index'], '0')
                data = bytes.fromhex(rom.findtext('part'))
                self.assertEqual((len(data), hashlib.sha256(data).hexdigest()), (length, sha))
                self.assertEqual(rom.attrib['md5'], hashlib.md5(data, usedforsecurity=False).hexdigest())
        with self.assertRaises(ValueError):
            fixtures.diagnostic('mister.unknown')

    def test_ninja_config_precedes_original_diagnostic_and_fails_closed_without_reference(self):
        root = ET.fromstring(fixtures.diagnostic('mister.ninjakun'))
        roms = root.findall('rom')
        self.assertEqual([rom.attrib['index'] for rom in roms], ['1', '0'])
        self.assertEqual(bytes.fromhex(roms[0].findtext('part')), b'\0')
        data = bytes.fromhex(roms[1].findtext('part'))
        self.assertEqual(len(data), 0x20000)
        self.assertEqual(hashlib.sha256(data).hexdigest(),
                         'dbd7538b8b819753bacfb31112fbfd439ebc3b33cb5c07bc945addb66e191751')
        self.assertEqual(roms[1].attrib['md5'], hashlib.md5(data, usedforsecurity=False).hexdigest())
        # Until a measured kit capture supplies a reference, no frame passes.
        self.assertFalse(fixtures.frame_matches('mister.ninjakun',
                         {'w': 256, 'h': 224, 'arcade_grid': '80' * 64,
                          'bright_frac': 0.9, 'settled': True}))

    def test_select_requires_one_exact_arcade_title(self):
        for core, title in fixtures.TITLES.items():
            with self.subTest(core=core):
                selected = {'title': title, 'system': 'arcade', 'id': core}
                wrong = {'title': title, 'system': 'spectrum', 'id': 'wrong'}
                self.assertEqual(fixtures.select(core, [wrong, selected]), core)
                for games in ([], [wrong], [selected, selected]):
                    with self.assertRaises(ValueError):
                        fixtures.select(core, games)
        with self.assertRaises(ValueError):
            fixtures.select('mister.unknown', [])

    def test_frame_requires_settled_native_known_fixture(self):
        for core, (width, height, signature) in fixtures.FRAMES.items():
            frame = {'w': width, 'h': height, 'arcade_grid': signature, 'bright_frac': 0.9, 'settled': True}
            self.assertTrue(fixtures.frame_matches(core, frame))
            for change in ({'settled': False}, {'arcade_grid': 'bad'}, {'w': 1920}, {'bright_frac': 0},
                           {'arcade_grid': '00' * 64}, {'arcade_grid': '6b' * 64}):
                self.assertFalse(fixtures.frame_matches(core, {**frame, **change}))
            for level in range(256):
                self.assertFalse(fixtures.frame_matches(core, {**frame, 'arcade_grid': bytes([level] * 64).hex()}))
            self.assertFalse(fixtures.frame_matches(core, None))
        self.assertFalse(fixtures.frame_matches('mister.unknown', {}))
        # A different sealed Sprint 1 build changed 45 pixels, but its
        # region averages differed by only two luminance units in one cell.
        w, h, grid = fixtures.FRAMES['mister.sprint1']
        modified = bytearray.fromhex(grid)
        modified[27] -= 2
        self.assertTrue(fixtures.frame_matches('mister.sprint1',
                        {'w': w, 'h': h, 'arcade_grid': modified.hex(), 'bright_frac': 0.72, 'settled': True}))
        modified[27] -= 20
        self.assertFalse(fixtures.frame_matches('mister.sprint1',
                         {'w': w, 'h': h, 'arcade_grid': modified.hex(), 'bright_frac': 0.72, 'settled': True}))

    def test_driver_selects_exact_fixture_and_fails_closed(self):
        shell = (ROOT / 'scripts/powerboat/hil-de25-core.sh').read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = shell.index('\n', shell.index(marker)) + 1
        patcher = ast.parse(shell[start:shell.index('\nPY\n', start)])
        assignment = next(node for node in patcher.body if isinstance(node, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == 'new_entry' for t in node.targets))
        entry = ast.literal_eval(assignment.value)
        code = 'def choose():\n' + textwrap.indent(textwrap.dedent(entry), '    ') + '\n    return game, entry\n'
        for core, title in fixtures.TITLES.items():
            with self.subTest(core=core):
                req = mock.Mock(return_value={'games': [{'id': core, 'title': title, 'system': 'arcade'}]})
                namespace = {'os': os, 'cli': mock.Mock(), 'req': req, 'check': mock.Mock()}
                exec(compile(code, '<arcade entry>', 'exec'), namespace)
                with mock.patch.dict(os.environ, {'C_CORE_ID': core,
                        'C_ARCADE_FIXTURES': str(ROOT / 'scripts/powerboat/de25_arcade_fixtures.py')}):
                    selected, entry = namespace['choose']()
                    self.assertEqual((selected, entry['core_id']), (core, core))
                    req.return_value = {'games': []}
                    with self.assertRaises(ValueError):
                        namespace['choose']()


if __name__ == '__main__':
    unittest.main()
