#!/usr/bin/env python3
"""Publish a local package catalog from verified core-dev candidates; no builds or kit access."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import tomllib

from core_dev import snapshot, MAX_ARCHIVE_BYTES
from core_dev_accept import candidate_arguments
from factory_video_parts import video_shell_profile
import recipes


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=False).encode()


def emit_system(system):
    """Write the canonical slug. Readers still accept colecovision."""
    if system == 'colecovision':
        return 'coleco'
    return system


def publish(root, metadata, prepared, output, *, board=recipes.DEFAULT_BOARD, native_pins=None):
    native_pins = native_pins or {}
    if native_pins.keys() - prepared.keys():
        raise ValueError("native pin lacks prepared package")
    root, output = Path(root).resolve(), Path(output).absolute()
    if output.exists() or output.is_symlink():
        raise FileExistsError(output)
    data = tomllib.loads(Path(metadata).read_text())
    if set(data) != {'version', 'source_id', 'cores'} or type(data['version']) is not int or data['version'] != 1:
        raise ValueError('invalid catalog metadata')
    if not re.fullmatch(r'[a-z0-9][a-z0-9.-]{0,127}', data['source_id']):
        raise ValueError('invalid source identity')
    rows = data['cores']
    if not isinstance(rows, list) or not rows:
        raise ValueError('empty catalog')
    seen = set()
    for row in rows:
        if set(row) != {'core_id', 'label', 'system', 'standing'} or row['core_id'] in seen:
            raise ValueError('invalid or duplicate core metadata')
        if row['core_id'] == 'fes.menu':
            raise ValueError('idle menu firmware is not a playable catalog core')
        if row['core_id'] not in native_pins:
            recipes.recipe_for(row['core_id'])
        if (not isinstance(row['label'], str) or not row['label'].strip() or len(row['label']) > 128
                or any(ord(c) < 32 for c in row['label'])
                or not re.fullmatch(r'[a-z0-9][a-z0-9-]{0,63}', row['system'])
                or row['standing'] not in ('supported', 'demo', 'experimental')):
            raise ValueError('invalid core metadata')
        seen.add(row['core_id'])
    if set(prepared) - seen:
        raise ValueError('candidate core is not in catalog')
    output.parent.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix='.core-catalog-', dir=output.parent))
    try:
        entries = []
        for row in sorted(rows, key=lambda r: r['core_id']):
            entry = dict(row)
            entry['system'] = emit_system(row['system'])
            if row['core_id'] in prepared:
                native = native_pins.get(row["core_id"])
                if native is None:
                    recipes.recipe_for(row["core_id"], board=board)
                receipt = Path(prepared[row['core_id']])
                provenance = {}
                arguments = candidate_arguments(receipt, provenance, board=board, native=native)
                if provenance['core_id'] != row['core_id']:
                    raise ValueError('candidate core differs from catalog')
                archive = Path(arguments[arguments.index('--archive') + 1])
                relative = 'packages/' + provenance['package_id'] + '.fcore'
                target = staging / relative
                target.parent.mkdir(exist_ok=True)
                observed = snapshot(archive, target, limit=MAX_ARCHIVE_BYTES, expected=provenance['archive_sha256'])
                program = '''import sys,json,hashlib
from pathlib import Path
sys.path.insert(0,sys.argv[1])
from importlib import import_module
namespace = 'boards.de25nano.package' if sys.argv[3] == 'de25-nano' else 'scripts'
x = import_module(namespace + '.core_package').read_package(Path(sys.argv[2]))
if x.fields['target']['platform'] != sys.argv[3].replace('-', '_'):
    raise ValueError('catalog package targets a different board')
print(json.dumps(dict(core_id=x.fields['core']['id'],package_id=x.package_id,manifest_sha256=hashlib.sha256(x.manifest_bytes).hexdigest(),payload_sha256=hashlib.sha256(x.payload_bytes).hexdigest(),descriptor=x.fields)))'''
                identity = json.loads(subprocess.check_output([sys.executable, '-I', '-c', program,
                    str(root / 'sources/misteross'), str(target), board], text=True))
                record = json.loads(receipt.read_text())
                if (identity['package_id'] != provenance['package_id'] or identity['core_id'] != row['core_id']
                        or identity['manifest_sha256'] != record['selection']['manifest_sha256']
                        or identity['payload_sha256'] != record['selection']['payload_sha256']):
                    raise ValueError('canonical package differs from prepared identity')
                profile = video_shell_profile(identity['descriptor'])
                if profile is not None and 'video_parts' not in provenance:
                    raise ValueError('factory video shell publication requires its selected parts inventory')
                if profile is None and 'video_parts' in provenance:
                    raise ValueError('factory video parts require an exact video shell profile')
                entry.update(package_id=identity['package_id'], archive_path=relative,
                             archive_sha256=observed['sha256'], archive_size=observed['size'])
                if 'video_parts' in provenance:
                    parts = []
                    for part in provenance['video_parts']:
                        relative = 'video-parts/' + part['archive_path']
                        target = staging / relative
                        target.parent.mkdir(parents=True, exist_ok=True)
                        snapshot(receipt.parent / 'core-video-parts' / part['archive_path'], target,
                                 limit=32 << 20, expected=part['archive_sha256'])
                        parts.append(dict(part, archive_path=relative))
                    entry['video_parts'] = parts
            entries.append(entry)
        result = dict(version=1, source_id=data['source_id'], entries=entries)
        result['catalog_sha256'] = hashlib.sha256(canonical(result)).hexdigest()
        (staging / 'catalog.json').write_bytes(canonical(result) + b'\n')
        # Never overwrite a publication, including an output that appeared during validation.
        output.mkdir()
        try:
            for member in sorted(staging.iterdir(), key=lambda p: p.name == "catalog.json"):
                os.rename(member, output / member.name)
        except BaseException:
            shutil.rmtree(output)
            raise
        return result
    finally:
        shutil.rmtree(staging)


def publish_release(root, prepared, output, *, board):
    """Use the same catalog for farm admission and export of a verified set."""
    metadata = root / 'config/core-library.toml'
    pins = {}
    if board == 'de10-nano' and set(prepared) == {'fes.zx81'}:
        # The development release has its own metadata. The family recipe
        # lives in the assembled tree, so validate against the qualified pin.
        metadata = root / 'config/de10-zx81-release.toml'
        qualification = prepared['fes.zx81'].with_name('qualification.json')
        pin = json.loads(qualification.read_bytes())['request'].get('native')
        if not isinstance(pin, dict) or pin.get('repo') != 'https://github.com/fes-system/fes-zx81':
            raise ValueError('ZX81 release requires its qualified native pin')
        pins['fes.zx81'] = pin
    return publish(root, metadata, prepared, output, board=board, native_pins=pins)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument('--board', choices=recipes.BOARDS, default=recipes.DEFAULT_BOARD)
    parser.add_argument('--metadata', default='config/core-library.toml')
    parser.add_argument('--prepared', action='append', default=[], metavar='CORE=PREPARED.JSON')
    parser.add_argument('--output', required=True)
    args = parser.parse_args(argv)
    try:
        prepared = {}
        for value in args.prepared:
            core, separator, path = value.partition('=')
            if not separator or not path or core in prepared:
                raise ValueError('invalid or duplicate prepared candidate')
            prepared[core] = Path(path)
        publish(Path(__file__).resolve().parents[1], args.metadata, prepared, args.output, board=args.board)
        print(str(Path(args.output).absolute() / 'catalog.json'))
        return 0
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        print(f'core catalog: {error}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
