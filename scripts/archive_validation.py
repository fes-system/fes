#!/usr/bin/env python3
"""Archive bulk validation payloads to Wizball NAS and write a lightweight pointer."""
import argparse
import hashlib
import os
from pathlib import Path, PurePosixPath
import shlex
import subprocess
import sys
import tempfile

DEFAULT_HOST = 'wizball'
DEFAULT_DEST = '/beast/archive/fes-validation'
MANIFEST_NAME = 'ARCHIVE_SHA256SUMS'
POINTER_NAME = 'ARCHIVE.md'
MAX_INLINE_FILES = 50


def _validate_name(name):
    """Ensure archive record names are safe single-component or clean relative paths."""
    candidate = PurePosixPath(name)
    posix = candidate.as_posix()
    if (not name or posix in ('.', '..') or candidate.is_absolute() or
            '..' in candidate.parts or any(p in ('', '.') for p in candidate.parts)):
        raise ValueError(f'invalid archive name: {name!r}')
    return posix


def collect_manifest(record_dir):
    """Return sorted (relative_posix_path, size_bytes, sha256_hex) entries for a directory."""
    root = Path(record_dir).resolve()
    if not root.is_dir():
        raise ValueError(f'record directory does not exist: {record_dir}')
    entries = []
    for path in sorted(root.rglob('*')):
        if not path.is_file() or path.is_symlink():
            continue
        rel = path.relative_to(root).as_posix()
        digest = hashlib.sha256()
        with path.open('rb') as handle:
            for chunk in iter(lambda: handle.read(65536), b''):
                digest.update(chunk)
        entries.append((rel, path.stat().st_size, digest.hexdigest()))
    if not entries:
        raise ValueError(f'record directory contains no files: {record_dir}')
    return entries


def format_sha256sums(entries):
    """Render standard sha256sum lines sorted by relative path."""
    return ''.join(f'{sha256}  {rel}\n' for rel, _, sha256 in entries)


def format_pointer_markdown(name, host, dest, entries, manifest_sha256):
    """Render a compact Markdown pointer suitable for committing under docs/validation/."""
    remote_dir = f'{dest.rstrip("/")}/{name}'
    total_bytes = sum(size for _, size, _ in entries)
    lines = [
        f'# Validation Archive: `{name}`',
        '',
        'Bulk validation payloads (images, captures, logs, and large dumps) are stored on Wizball rather than committed to `main`.',
        '',
        f'- **Location:** `{host}:{remote_dir}`',
        f'- **Files archived:** {len(entries)}',
        f'- **Total bytes:** {total_bytes:,}',
        f'- **{MANIFEST_NAME} digest:** `{manifest_sha256}`',
        '',
        '## Archived files',
        '',
    ]
    if len(entries) <= MAX_INLINE_FILES:
        for rel, size, _ in entries:
            lines.append(f'- `{rel}` ({size:,} bytes)')
    else:
        shown = set()
        for rel, size, _ in entries:
            if rel == 'runs.jsonl' or rel.endswith('/runs.jsonl'):
                lines.append(f'- `{rel}` ({size:,} bytes)')
                shown.add(rel)
        remaining = MAX_INLINE_FILES - len(shown)
        for rel, size, _ in entries:
            if rel in shown:
                continue
            if remaining <= 0:
                break
            lines.append(f'- `{rel}` ({size:,} bytes)')
            shown.add(rel)
            remaining -= 1
        omitted = len(entries) - len(shown)
        if omitted > 0:
            lines.append(f'- ...and {omitted:,} more files listed in remote `{MANIFEST_NAME}`')
    lines.extend([
        '',
        'Retrieve with:',
        '',
        '```sh',
        f'rsync -av {host}:{remote_dir}/ ./out/validation/{name}/',
        '```',
        '',
    ])
    return '\n'.join(lines)


def _remote_install_script(remote_dir):
    """Build a POSIX sh script that stages, verifies, and atomically installs remote_dir."""
    parent = PurePosixPath(remote_dir).parent.as_posix()
    q_parent = shlex.quote(parent)
    q_target = shlex.quote(remote_dir)
    q_manifest = shlex.quote(MANIFEST_NAME)
    return '\n'.join([
        'set -eu',
        f'parent={q_parent}',
        f'target={q_target}',
        'mkdir -p "$parent"',
        'if [ -e "$target" ]; then',
        '  echo "archive already exists: $target" >&2',
        '  exit 1',
        'fi',
        'staging=$(mktemp -d "$parent/.staging-XXXXXX")',
        'cleanup() {',
        '  if [ -n "${staging:-}" ] && [ -d "$staging" ]; then',
        '    rm -rf "$staging"',
        '  fi',
        '}',
        'trap cleanup EXIT INT TERM',
        'tar -xf - -C "$staging"',
        'if command -v sha256sum >/dev/null 2>&1; then',
        f'  (cd "$staging" && sha256sum -c {q_manifest} >/dev/null)',
        'else',
        f'  (cd "$staging" && shasum -a 256 -c {q_manifest} >/dev/null)',
        'fi',
        'if [ -e "$target" ]; then',
        '  echo "archive already exists: $target" >&2',
        '  exit 1',
        'fi',
        'if ! mv -T --no-clobber -- "$staging" "$target"; then',
        '  echo "archive publish failed: target already exists: $target" >&2',
        '  exit 1',
        'fi',
        'if [ -e "$staging" ] || [ ! -d "$target" ]; then',
        '  echo "archive publish failed: target already exists: $target" >&2',
        '  exit 1',
        'fi',
        'staging=""',
    ])


def _stream_archive(root, rel_files, sums_text, host, remote_dir):
    """Stream record files plus a separate verification manifest and install atomically."""
    if MANIFEST_NAME in rel_files:
        raise ValueError(f'record directory must not already contain {MANIFEST_NAME}')
    install_script = _remote_install_script(remote_dir)
    # Tar still parses options after -f's archive operand. A valid archive
    # member such as --help must be made unambiguously positional.
    tar_files = [f'./{rel}' if rel.startswith('-') else rel for rel in rel_files]
    with tempfile.TemporaryDirectory(prefix='fes-archive-') as staging:
        manifest_path = Path(staging) / MANIFEST_NAME
        manifest_path.write_text(sums_text, encoding='utf-8')
        tar_proc = subprocess.Popen(
            ['tar', '-C', str(root), '-cf', '-', *tar_files, '-C', staging, MANIFEST_NAME],
            stdout=subprocess.PIPE,
            env={**os.environ, 'COPYFILE_DISABLE': '1'},
        )
        try:
            subprocess.run(
                ['ssh', '-o', 'BatchMode=yes', host, install_script],
                stdin=tar_proc.stdout,
                check=True,
            )
        finally:
            if tar_proc.stdout is not None:
                tar_proc.stdout.close()
            if tar_proc.wait() != 0:
                raise subprocess.CalledProcessError(tar_proc.returncode, tar_proc.args)


def archive_record(record_dir, name, *, host=DEFAULT_HOST, dest=DEFAULT_DEST,
                   pointer_dir=None, dry_run=False):
    """Compute manifest, transfer record files to Wizball via tar|ssh, and optionally write pointer."""
    clean_name = _validate_name(name)
    root = Path(record_dir).resolve()
    entries = collect_manifest(root)
    sums_text = format_sha256sums(entries)
    manifest_sha256 = hashlib.sha256(sums_text.encode('utf-8')).hexdigest()
    remote_dir = f'{dest.rstrip("/")}/{clean_name}'
    rel_files = [rel for rel, _, _ in entries]

    pointer_path = None
    staged_path = None
    if pointer_dir is not None:
        pdir = Path(pointer_dir)
        pointer_path = pdir / POINTER_NAME
        if pointer_path.exists():
            raise FileExistsError(f'refusing to overwrite existing archive pointer: {pointer_path}')
        if not dry_run:
            pointer_text = format_pointer_markdown(clean_name, host, dest, entries, manifest_sha256)
            pdir.mkdir(parents=True, exist_ok=True)
            fd, tmp_name = tempfile.mkstemp(dir=pdir, prefix='.tmp-archive-md-')
            staged_path = Path(tmp_name)
            try:
                with os.fdopen(fd, 'w', encoding='utf-8') as handle:
                    handle.write(pointer_text)
                    handle.flush()
                    os.fsync(handle.fileno())
            except BaseException:
                staged_path.unlink(missing_ok=True)
                raise

    try:
        if not dry_run:
            _stream_archive(root, rel_files, sums_text, host, remote_dir)
            if staged_path is not None:
                os.link(staged_path, pointer_path)
    finally:
        if staged_path is not None:
            staged_path.unlink(missing_ok=True)

    return {
        'name': clean_name,
        'host': host,
        'remote_dir': remote_dir,
        'file_count': len(entries),
        'total_bytes': sum(size for _, size, _ in entries),
        'manifest_sha256': manifest_sha256,
        'pointer_path': str(pointer_path) if pointer_path is not None else None,
        'dry_run': dry_run,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--record', required=True, help='Local directory of validation files to archive')
    parser.add_argument('--name', required=True, help='Archive record directory name under dest')
    parser.add_argument('--host', default=DEFAULT_HOST, help=f'SSH target host (default: {DEFAULT_HOST})')
    parser.add_argument('--dest', default=DEFAULT_DEST, help=f'Remote base directory (default: {DEFAULT_DEST})')
    parser.add_argument('--pointer-dir', help=f'Optional repo docs/validation/<name> directory to write {POINTER_NAME} pointer')
    parser.add_argument('--dry-run', action='store_true', help='Compute manifest and print transfer plan without SSH/writes')
    args = parser.parse_args(argv)
    try:
        result = archive_record(
            args.record,
            args.name,
            host=args.host,
            dest=args.dest,
            pointer_dir=args.pointer_dir,
            dry_run=args.dry_run,
        )
    except (ValueError, OSError, subprocess.SubprocessError) as error:
        parser.exit(1, str(error) + '\n')
    print(f"archived {result['file_count']} files ({result['total_bytes']} bytes) -> {result['host']}:{result['remote_dir']} sha256={result['manifest_sha256']}")
    return 0


if __name__ == '__main__':
    sys.exit(main())
