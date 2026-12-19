import importlib.util
from io import BytesIO
import json
import re
from pathlib import Path
import sys
import tempfile
import unittest
from zipfile import ZipFile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))

spec = importlib.util.spec_from_file_location('starter_games', ROOT / 'scripts/starter_games.py')
sg = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sg)


def zip_bytes(members):
    out = BytesIO()
    with ZipFile(out, 'w') as archive:
        for name, data in members.items():
            archive.writestr(name, data)
    return out.getvalue()


class StarterGamesTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.out = Path(self.tmp.name) / 'out'
        self.game = b'NES\x1a' + b'\x00' * 60
        self.zip = zip_bytes({'demo-0.1/demo.nes': self.game, 'demo-0.1/COPYING': b'GPL text',
                              'demo-0.1/src/main.s': b'; source'})
        self.entry = dict(sg.STARTER_GAMES[0], id='demo', name='Demo', file='Demo.nes',
                          archive=dict(url='https://example.invalid/demo-0.1.zip', sha256=sg.sha256(self.zip)),
                          member='demo.nes', size=len(self.game), sha256=sg.sha256(self.game),
                          licence_member='COPYING')
        self.fetched = []

    def fetcher(self, url, digest, cache):
        self.fetched.append(url)
        self.assertEqual(digest, sg.sha256(self.zip))
        return self.zip

    def test_stages_game_licence_and_manifest(self):
        [data] = sg.stage(self.out, Path(self.tmp.name) / 'cache', games=[self.entry], fetcher=self.fetcher)
        directory = self.out / 'demo'
        self.assertEqual(sorted(p.name for p in directory.iterdir()), ['Demo.nes', 'LICENSE.txt', 'manifest.json'])
        self.assertEqual((directory / 'Demo.nes').read_bytes(), self.game)
        self.assertEqual((directory / 'LICENSE.txt').read_bytes(), b'GPL text')
        self.assertEqual(json.loads((directory / 'manifest.json').read_text()), data)
        self.assertEqual(data['format'], 1)
        self.assertEqual(data['licence_file'], 'LICENSE.txt')
        self.assertEqual(data['origins'], [self.entry['archive']])
        self.assertEqual(data['sources'], [self.entry['archive']])

    def test_a_game_that_does_not_match_its_pin_stages_nothing(self):
        entry = dict(self.entry, sha256='0' * 64)
        with self.assertRaisesRegex(ValueError, 'pinned SHA-256'):
            sg.stage(self.out, Path(self.tmp.name) / 'cache', games=[self.entry, entry], fetcher=self.fetcher)
        self.assertFalse(self.out.exists())

    def test_missing_licence_member_is_refused(self):
        entry = dict(self.entry, licence_member='LICENSE')
        with self.assertRaisesRegex(ValueError, 'named LICENSE'):
            sg.stage(self.out, Path(self.tmp.name) / 'cache', games=[entry], fetcher=self.fetcher)

    def test_refuses_non_empty_output(self):
        self.out.mkdir()
        (self.out / 'x').write_text('x')
        with self.assertRaisesRegex(ValueError, 'not empty'):
            sg.stage(self.out, Path(self.tmp.name) / 'cache', games=[self.entry], fetcher=self.fetcher)

    def test_the_starter_set_is_the_agreed_one(self):
        self.assertEqual([g['id'] for g in sg.STARTER_GAMES], ['thwaite', 'concentration-room'])
        for game in sg.STARTER_GAMES:
            data = sg.manifest(game)
            self.assertEqual(data['system'], 'nes')
            self.assertNotIn('-NC', data['licence'].upper())
            self.assertTrue(data['sources'], 'GPL games list their source')
            self.assertTrue(game['archive']['url'].startswith('https://'))
            self.assertLessEqual(game['size'], sg.MAX_GAME)
            # internal/objectarchive.NameRE: kits refuse other file names.
            self.assertRegex(game['file'], r'^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$')


if __name__ == '__main__':
    unittest.main()
