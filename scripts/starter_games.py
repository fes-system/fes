#!/usr/bin/env python3
"""Stage the catalog's starter games as object directories.

Each starter game is a free game the catalog offers for one system
(internal/startergame, ADR 0014): manifest.json (format 1), the game file and
its licence text. The publisher's `[[starter_games]] dir=` packs each
directory into the archive a kit installs into that system's
"Starter games" folder.

Every game here comes from its author's own release archive, pinned by
SHA-256, which holds the game, its licence and its source, so the same
archive is the game's origin and its corresponding source. Only licences
that allow selling the game with a kit are listed (no NonCommercial terms).

    python3 scripts/starter_games.py --output /tmp/starter-games
"""
import argparse
from io import BytesIO
import json
from pathlib import Path
import sys
from zipfile import ZipFile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from bundled_firmware import default_cache_dir, fetch, sha256  # noqa: E402

FORMAT = 1
MAX_GAME = 8 << 20

GPL3_NAME = 'GNU General Public License v3 or later'
STARTER_GAMES = (
    dict(id='thwaite', name='Thwaite', version='0.03', system='nes', author='Damian Yerrick',
         archive=dict(url='https://pineight.com/nes/thwaite-0.03.zip',
                      sha256='a782f6f22bac791fd30eef16933ee59d61fb83b68e3247d87b1df603c894ecd9'),
         member='thwaite.nes', file='Thwaite.nes', size=24592,
         sha256='3543ebf804f80abb19acfde4630a909a7485e2d69487900fd93b5698c412adc5',
         licence_member='gpl-3.0.txt', licence='GPL-3.0-or-later', licence_name=GPL3_NAME,
         notice='Copyright 2011 Damian Yerrick. Free software under GPL-3.0-or-later; '
                'the release archive listed as its source holds the source code.'),
    dict(id='concentration-room', name='Concentration Room', version='0.02', system='nes',
         author='Damian Yerrick',
         archive=dict(url='https://pineight.com/croom/ConcentrationRoom-0.02.zip',
                      sha256='0e9773924b5d8b53d727f3359b62f3730ec95f139d64242236cb9ec28f871566'),
         member='croom.nes', file='Concentration-Room.nes', size=24592,
         sha256='6a43202f8b7793f78832c47b67ca3aeb12165140a1e38f0a5043855b2e3d53cd',
         licence_member='GPLv3.txt', licence='GPL-3.0-or-later', licence_name=GPL3_NAME,
         notice='Copyright 2010 Damian Yerrick. Free software under GPL-3.0-or-later; '
                'the release archive listed as its source holds the source code.'),
)


def zip_member(name, data, member):
    """One file from a zip archive, found by its base name in any folder."""
    with ZipFile(BytesIO(data)) as archive:
        matches = [info for info in archive.infolist()
                   if not info.is_dir() and info.filename.rsplit('/', 1)[-1] == member]
        if len(matches) != 1:
            raise ValueError(f'{name} holds {len(matches)} files named {member}, want 1')
        if matches[0].file_size > MAX_GAME:
            raise ValueError(f'{name}: {member} is too large')
        return archive.read(matches[0])


def manifest(entry):
    location = dict(entry['archive'])
    return dict(format=FORMAT, id=entry['id'], name=entry['name'], version=entry['version'],
                system=entry['system'], author=entry['author'], file=entry['file'],
                size=entry['size'], sha256=entry['sha256'], licence=entry['licence'],
                licence_name=entry['licence_name'], licence_file='LICENSE.txt',
                notice=entry['notice'], origins=[location], sources=[dict(location)])


def stage(output, cache, games=STARTER_GAMES, fetcher=fetch):
    """Write each game's object directory under output; return the manifests."""
    output = Path(output)
    if output.exists() and any(output.iterdir()):
        raise ValueError(f'{output} is not empty')
    built = []
    for entry in games:
        archive = fetcher(entry['archive']['url'], entry['archive']['sha256'], cache)
        game = zip_member(entry['id'], archive, entry['member'])
        if len(game) != entry['size'] or sha256(game) != entry['sha256']:
            raise ValueError(f"{entry['id']}: {entry['member']} does not match its pinned SHA-256")
        licence = zip_member(entry['id'], archive, entry['licence_member'])
        data = manifest(entry)
        built.append((entry, game, licence, data))
    output.mkdir(parents=True, exist_ok=True)
    for entry, game, licence, data in built:
        directory = output / entry['id']
        directory.mkdir()
        files = {entry['file']: game, 'LICENSE.txt': licence,
                 'manifest.json': (json.dumps(data, indent=2, ensure_ascii=False) + '\n').encode()}
        for name, content in files.items():
            (directory / name).write_bytes(content)
            (directory / name).chmod(0o444)
    return [data for *_, data in built]


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--output', type=Path, required=True, help='new directory for the starter game objects')
    parser.add_argument('--cache', type=Path, default=default_cache_dir() / 'starter-games')
    args = parser.parse_args()
    staged = stage(args.output, args.cache)
    print(json.dumps({'output': str(args.output.resolve()),
                      'starter_games': [{'id': m['id'], 'system': m['system'], 'sha256': m['sha256']} for m in staged]},
                     indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError) as error:
        raise SystemExit('starter-games: ' + str(error))
