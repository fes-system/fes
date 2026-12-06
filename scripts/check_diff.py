"""Check new whitespace and forbid bulk validation payloads without rewriting preserved imports."""
import argparse
from pathlib import Path, PurePosixPath
import subprocess
import tomllib

VALIDATION_ROOTS = ('docs/validation', 'sources/misteross/docs/validation')
MAX_VALIDATION_FILE_BYTES = 100 * 1024
MAX_MARKDOWN_JSON_VALIDATION_FILE_BYTES = 256 * 1024
FORBIDDEN_VALIDATION_SUFFIXES = frozenset({
    '.png', '.jpg', '.jpeg', '.gif', '.bmp', '.webp', '.rgb', '.ppm',
    '.mkv', '.mp4', '.mov', '.webm', '.wav', '.flac', '.mp3', '.ogg',
    '.gz', '.tgz', '.zip', '.tar', '.bz2', '.xz', '.zst', '.7z',
    '.log', '.jsonl', '.stdout', '.stderr', '.pcap', '.rpt', '.sof', '.rbf', '.bin',
})


def _check_validation_payloads(root, base, head):
    changed = subprocess.run(
        ['git', '-C', str(root), 'diff', '-z', '--no-renames', '--name-only', '--diff-filter=AM',
         base, head, '--', *VALIDATION_ROOTS],
        check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, input=b'',
    ).stdout
    failures = []
    for raw_name in changed.split(b'\0'):
        if not raw_name:
            continue
        name = raw_name.decode()
        suffix = PurePosixPath(name).suffix.lower()
        if suffix in FORBIDDEN_VALIDATION_SUFFIXES:
            failures.append(
                f'{name}: bulk validation payload ({suffix}) belongs on Wizball '
                '(/beast/archive/fes-validation/) via scripts/archive_validation.py'
            )
            continue
        limit = (MAX_MARKDOWN_JSON_VALIDATION_FILE_BYTES
                 if suffix in ('.md', '.json') else MAX_VALIDATION_FILE_BYTES)
        size_out = git(root, 'cat-file', '-s', f'{head}:{name}').stdout.strip()
        size = int(size_out)
        if size > limit:
            failures.append(
                f'{name}: {size} bytes exceeds {limit} byte limit '
                'under docs/validation/; archive via scripts/archive_validation.py'
            )
    return failures


def git(root, *args, check=True):
    return subprocess.run(['git', '-C', str(root), *args], check=check,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, input='')


def check(root, base, head='HEAD', fallback_base=None):
    head = git(root, 'rev-parse', '--verify', '--end-of-options', head + '^{commit}').stdout.strip()
    # New-branch pushes have no before commit. Compare their changes with
    # the default branch when provided; the test planner still runs all lanes.
    if base == '0' * 40 and fallback_base:
        base = fallback_base
    empty = base == '0' * 40
    if empty:
        base = git(root, 'hash-object', '-t', 'tree', '--stdin').stdout.strip()
    else:
        base = git(root, 'merge-base', base, head).stdout.strip()
    manifest = git(root, 'show', head + ':config/source-imports.toml', check=False)
    imports = tomllib.loads(manifest.stdout).get('imports', {}) if manifest.returncode == 0 else {}
    exclusions, checks = [], []
    for name, item in imports.items():
        path = 'sources/' + name
        if name not in ('FogCast', 'libmister-runtime', 'misteross', 'mister-packages') or item['path'] != path:
            raise ValueError('invalid imported module path')
        before = git(root, 'ls-tree', base, '--', path).stdout
        if before.startswith('040000 tree '):
            continue
        # The exemption covers only a history-preserving initial import. New
        # edits are diffed against the retained original module tree below.
        original = item['imported_commit']
        git(root, 'merge-base', '--is-ancestor', original, head)
        tree = git(root, 'rev-parse', original + '^{tree}').stdout.strip()
        if tree != item['tree']:
            raise ValueError('import tree differs from original history')
        if before and before.split()[2] != item['prior_gitlink']:
            raise ValueError('import prior gitlink differs from comparison base')
        if before:
            git(root, 'merge-base', '--is-ancestor', item['prior_gitlink'], original)
        exclusions.append(':(exclude)' + path)
        checks.append((path, tree, head + ':' + path, []))
    checks.insert(0, ('FES', base, head, ['--', '.', *exclusions]))
    errors = []
    for label, before, after, paths in checks:
        result = git(root, 'diff', '--check', before, after, *paths, check=False)
        if result.returncode:
            errors.append(label + ':\n' + result.stdout + result.stderr)
    errors.extend(_check_validation_payloads(root, base, head))
    if errors:
        raise ValueError('\n'.join(errors))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', required=True)
    parser.add_argument('--head', default='HEAD')
    parser.add_argument('--fallback-base', help='comparison base for a new-branch push or manual run')
    args = parser.parse_args()
    try:
        check(Path.cwd(), args.base, args.head, args.fallback_base)
    except (ValueError, KeyError, subprocess.CalledProcessError) as error:
        parser.exit(1, str(error) + '\n')


if __name__ == '__main__':
    main()
