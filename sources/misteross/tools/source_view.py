#!/usr/bin/env python3
"""Materialize and check a diagnostic view of selected committed Git blobs.

This Linux-only diagnostic reads selected blobs from an exact Git commit, not
the working tree. It excludes non-executable Markdown under the existing
compiler-markdown-v1 selection policy and rejects a root with no included
files. The result is not immutable and must not be used to authorize builds or
sealing. The caller must retain the receipt digest from creation independently.
A failed create may leave a partial bundle; only the digest returned by a
successful create is trusted. Verification checks bytes, modes and directory
membership at that moment; it does not bind owner, timestamps or inode
continuity and cannot exclude concurrent same-user changes. The bundle's
parent must be caller-owned and private, with no concurrent same-user writer.
The checks are not a mount-isolation boundary.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import selectors
import stat
import subprocess
import sys
import time
import unicodedata


CLASSIFICATION = 'diagnostic-not-for-build'
MAX_ROOTS = 128
MAX_ENTRIES = 10_000
MAX_DIRECTORIES = 10_000
MAX_DEPTH = 64
MAX_PATH_BYTES = 4096
MAX_TOTAL_PATH_BYTES = 8 * 1024 * 1024
MAX_TREE_BYTES = 16 * 1024 * 1024
MAX_FILE_BYTES = 64 * 1024 * 1024
MAX_TOTAL_BYTES = 512 * 1024 * 1024
MAX_RECEIPT_BYTES = 16 * 1024 * 1024
TIME_LIMIT_SECONDS = 120


class SourceViewError(ValueError):
    """The selected snapshot or its verification could not be established."""


def _capabilities() -> None:
    # O_PATH and procfs let verification inspect a candidate inode before
    # opening it for reading, including if its pathname changes concurrently.
    if (sys.platform != 'linux' or not hasattr(os, 'O_PATH') or
            not hasattr(os, 'O_NOFOLLOW') or not hasattr(os, 'O_DIRECTORY') or
            os.open not in os.supports_dir_fd or os.mkdir not in os.supports_dir_fd or
            os.link not in os.supports_dir_fd or os.link not in os.supports_follow_symlinks or
            os.unlink not in os.supports_dir_fd or
            os.stat not in os.supports_dir_fd or os.stat not in os.supports_follow_symlinks or
            os.scandir not in os.supports_fd or not Path('/proc/self/fd').is_dir()):
        raise SourceViewError('required Linux descriptor-safe facilities are unavailable')


def _path(value: object, *, dot: bool = False) -> str:
    if not isinstance(value, str) or not value:
        raise SourceViewError('path must be a nonempty string')
    try:
        encoded = value.encode('utf-8')
    except UnicodeError as exc:
        raise SourceViewError('path is not UTF-8') from exc
    if (len(encoded) > MAX_PATH_BYTES or '\\' in value or
            any(ord(c) < 32 or 127 <= ord(c) <= 159 for c in value) or
            unicodedata.normalize('NFC', value) != value):
        raise SourceViewError('path contains unsupported characters')
    if value == '.' and dot:
        return value
    parsed = PurePosixPath(value)
    if (parsed.is_absolute() or str(parsed) != value or not parsed.parts or len(parsed.parts) > MAX_DEPTH or
            any(part in ('', '.', '..') for part in parsed.parts)):
        raise SourceViewError('path must be normalized and relative')
    return value


def _git_env() -> dict[str, str]:
    env = {key: value for key, value in os.environ.items() if not key.startswith('GIT_')}
    env.update(GIT_NO_LAZY_FETCH='1', GIT_OPTIONAL_LOCKS='0', GIT_TERMINAL_PROMPT='0',
               GIT_LITERAL_PATHSPECS='1', GIT_NO_REPLACE_OBJECTS='1',
               GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull, LC_ALL='C')
    return env


def _git(repo: Path, args: list[str], maximum: int, deadline: float) -> bytes:
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise SourceViewError('source-view time limit exceeded')
    try:
        process = subprocess.Popen(['git', '-C', str(repo), *args], stdout=subprocess.PIPE,
                                   stderr=subprocess.DEVNULL, env=_git_env())
    except OSError as exc:
        raise SourceViewError('Git could not be started') from exc
    pieces: list[bytes] = []
    size = 0
    selector = selectors.DefaultSelector()
    try:
        assert process.stdout is not None
        selector.register(process.stdout, selectors.EVENT_READ)
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or not selector.select(remaining):
                raise SourceViewError('Git source lookup timed out')
            block = os.read(process.stdout.fileno(), min(65536, maximum + 1 - size))
            if not block:
                break
            size += len(block)
            if size > maximum:
                raise SourceViewError('Git source lookup exceeds its size limit')
            pieces.append(block)
        if process.wait(timeout=max(0.001, deadline - time.monotonic())) != 0:
            raise SourceViewError('Git source or pinned revision is unavailable')
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise SourceViewError('Git source lookup failed') from exc
    finally:
        selector.close()
        if process.poll() is None:
            process.kill()
            process.wait()
        if process.stdout is not None:
            process.stdout.close()
    return b''.join(pieces)


def _repo_and_format(repository: str, revision: str, deadline: float) -> tuple[Path, str]:
    try:
        repo = Path(repository).resolve(strict=True)
    except OSError as exc:
        raise SourceViewError('repository is unavailable') from exc
    if not repo.is_dir():
        raise SourceViewError('repository must be a directory')
    object_format = _git(repo, ['rev-parse', '--show-object-format'], 128, deadline).strip().decode('ascii')
    length = {'sha1': 40, 'sha256': 64}.get(object_format)
    if length is None or not re.fullmatch(r'[0-9a-f]{%d}' % length, revision):
        raise SourceViewError('revision must be a full lowercase commit ID')
    actual = _git(repo, ['rev-parse', '--verify', revision + '^{commit}'], 128, deadline).strip().decode('ascii')
    if actual != revision:
        raise SourceViewError('revision does not identify that exact commit')
    return repo, object_format


def _blob(repo: Path, oid: str, size: int, deadline: float) -> bytes:
    data = _git(repo, ['cat-file', 'blob', oid], size, deadline)
    if len(data) != size:
        raise SourceViewError('Git blob size changed or is invalid')
    return data


def _manifest(repository: str, revision: str, source_path: str, roots: list[str],
              deadline: float) -> tuple[Path, dict]:
    source_path = _path(source_path, dot=True)
    if not roots or len(roots) > MAX_ROOTS:
        raise SourceViewError('supply a bounded nonempty set of source roots')
    roots = sorted(set(_path(root) for root in roots))
    repo, object_format = _repo_and_format(repository, revision, deadline)
    prefix = '' if source_path == '.' else source_path + '/'
    entries: dict[str, tuple[str, str]] = {}
    for root in roots:
        selected = prefix + root
        raw = _git(repo, ['ls-tree', '-r', '-z', '--full-tree', revision, '--', selected],
                   MAX_TREE_BYTES, deadline)
        if not raw or not raw.endswith(b'\0'):
            raise SourceViewError('source root has no complete tracked entries: ' + root)
        kept = 0
        for entry in raw[:-1].split(b'\0'):
            try:
                metadata, raw_path = entry.split(b'\t', 1)
                mode, kind, oid = metadata.decode('ascii').split(' ')
                full = raw_path.decode('utf-8')
            except (ValueError, UnicodeError) as exc:
                raise SourceViewError('invalid Git tree entry') from exc
            if mode not in ('100644', '100755') or kind != 'blob':
                raise SourceViewError('source view requires regular Git blobs')
            if not (full == selected or full.startswith(selected + '/')) or not full.startswith(prefix):
                raise SourceViewError('Git tree entry is outside the selected root')
            path = _path(full[len(prefix):])
            if not re.fullmatch(r'[0-9a-f]{%d}' % (40 if object_format == 'sha1' else 64), oid):
                raise SourceViewError('invalid Git object ID')
            # Match the existing compiler-markdown-v1 source closure policy.
            if mode == '100644' and PurePosixPath(path).suffix.lower() in ('.md', '.markdown'):
                continue
            previous = entries.get(path)
            if previous is not None and previous != (mode, oid):
                raise SourceViewError('conflicting selected Git entries')
            entries[path] = (mode, oid)
            kept += 1
            if len(entries) > MAX_ENTRIES:
                raise SourceViewError('too many selected source files')
        if not kept:
            raise SourceViewError('source root has no included functional files: ' + root)

    # Check ancestors as well as file names: they may collide on case-folding
    # filesystems even when every complete path differs.
    names: dict[str, str] = {}
    kinds: dict[str, str] = {}
    directories: dict[str, set[str]] = {'.': set()}
    path_bytes = 0
    for path in sorted(entries):
        parts = path.split('/')
        parent = '.'
        for index, name in enumerate(parts):
            current = name if parent == '.' else parent + '/' + name
            folded = current.casefold()
            if folded in names and names[folded] != current:
                raise SourceViewError('selected paths collide under case folding')
            names[folded] = current
            kind = 'file' if index == len(parts) - 1 else 'directory'
            if current in kinds and kinds[current] != kind:
                raise SourceViewError('selected file conflicts with a directory')
            if current not in kinds:
                path_bytes += len(current.encode('utf-8'))
                if path_bytes > MAX_TOTAL_PATH_BYTES:
                    raise SourceViewError('selected source paths exceed their size limit')
            kinds[current] = kind
            directories[parent].add(name)
            if kind == 'directory':
                directories.setdefault(current, set())
                if len(directories) > MAX_DIRECTORIES:
                    raise SourceViewError('too many selected source directories')
            parent = current

    files = {}
    total = 0
    for path, (mode, oid) in sorted(entries.items()):
        size_raw = _git(repo, ['cat-file', '-s', oid], 64, deadline).strip()
        if not size_raw.isdigit():
            raise SourceViewError('invalid Git blob size')
        size = int(size_raw)
        total += size
        if size > MAX_FILE_BYTES or total > MAX_TOTAL_BYTES:
            raise SourceViewError('selected source exceeds its size limit')
        data = _blob(repo, oid, size, deadline)
        files[path] = {'git_mode': mode, 'git_oid': oid, 'size': size,
                       'sha256': hashlib.sha256(data).hexdigest()}
    result = {'format': 1, 'classification': CLASSIFICATION, 'selection_policy': 'compiler-markdown-v1',
              'object_format': object_format,
              'revision': revision, 'source_path': source_path, 'roots': roots,
              'directories': {path: sorted(children) for path, children in sorted(directories.items())},
              'files': files}
    return repo, result


def _canonical(value: object) -> bytes:
    return (json.dumps(value, ensure_ascii=True, sort_keys=True, separators=(',', ':')) + '\n').encode('ascii')


def _directory_fd(root_fd: int, relative: str) -> int:
    fd = os.dup(root_fd)
    try:
        if relative != '.':
            for name in relative.split('/'):
                child = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=fd)
                os.close(fd)
                fd = child
        return fd
    except BaseException:
        os.close(fd)
        raise


def _private_parent(path: Path) -> tuple[Path, int]:
    parent = path.parent.resolve(strict=True)
    fd = os.open(parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC)
    metadata = os.fstat(fd)
    mode = stat.S_IMODE(metadata.st_mode)
    if metadata.st_uid != os.geteuid() or mode & 0o077 or mode & 0o700 != 0o700:
        os.close(fd)
        raise SourceViewError('bundle parent must be caller-owned and private')
    return parent, fd


def _check_parent(parent: Path, fd: int) -> None:
    opened = os.fstat(fd)
    named = os.stat(parent, follow_symlinks=False)
    mode = stat.S_IMODE(opened.st_mode)
    if ((opened.st_dev, opened.st_ino) != (named.st_dev, named.st_ino) or
            opened.st_uid != os.geteuid() or mode & 0o077 or mode & 0o700 != 0o700):
        raise SourceViewError('bundle parent changed or is no longer private')


def _write_all(fd: int, data: bytes, deadline: float) -> None:
    view = memoryview(data)
    while view:
        if time.monotonic() > deadline:
            raise SourceViewError('source-view time limit exceeded')
        written = os.write(fd, view)
        if written <= 0:
            raise SourceViewError('short snapshot write')
        view = view[written:]


def _stable(st: os.stat_result) -> tuple:
    return (st.st_dev, st.st_ino, st.st_mode, st.st_nlink, st.st_size, st.st_mtime_ns, st.st_ctime_ns)


def _names(fd: int, maximum: int) -> list[str]:
    result = []
    with os.scandir(fd) as entries:
        for entry in entries:
            result.append(entry.name)
            if len(result) > maximum:
                raise SourceViewError('directory contains unexpected extra entries')
    return sorted(result)


def _read_regular(parent_fd: int, name: str, maximum: int, expected_mode: int, deadline: float) -> bytes:
    reference = os.open(name, os.O_PATH | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=parent_fd)
    try:
        before = os.fstat(reference)
        if (not stat.S_ISREG(before.st_mode) or before.st_nlink != 1 or
                stat.S_IMODE(before.st_mode) != expected_mode or before.st_size > maximum):
            raise SourceViewError('view entry is not the expected independent regular file: ' + name)
        fd = os.open('/proc/self/fd/' + str(reference), os.O_RDONLY | os.O_NONBLOCK | os.O_CLOEXEC)
        try:
            if _stable(os.fstat(fd)) != _stable(before):
                raise SourceViewError('view file changed while opening: ' + name)
            chunks = []
            remaining = maximum + 1
            while remaining:
                if time.monotonic() > deadline:
                    raise SourceViewError('source-view time limit exceeded')
                chunk = os.read(fd, min(65536, remaining))
                if not chunk:
                    break
                chunks.append(chunk)
                remaining -= len(chunk)
            data = b''.join(chunks)
            if len(data) > maximum or _stable(os.fstat(fd)) != _stable(before):
                raise SourceViewError('view file changed while reading: ' + name)
        finally:
            os.close(fd)
        after = os.stat(name, dir_fd=parent_fd, follow_symlinks=False)
        if _stable(after) != _stable(before):
            raise SourceViewError('view pathname changed while reading: ' + name)
        return data
    finally:
        os.close(reference)


def _verify_view(view_fd: int, manifest: dict, deadline: float) -> None:
    files, directories = manifest['files'], manifest['directories']
    root_device = os.fstat(view_fd).st_dev
    for directory, expected in directories.items():
        if time.monotonic() > deadline:
            raise SourceViewError('source-view time limit exceeded')
        fd = _directory_fd(view_fd, directory)
        try:
            before = os.fstat(fd)
            if (not stat.S_ISDIR(before.st_mode) or stat.S_IMODE(before.st_mode) != 0o555 or
                    before.st_dev != root_device):
                raise SourceViewError('view directory has unexpected identity or mode: ' + directory)
            if _names(fd, len(expected)) != expected:
                raise SourceViewError('view directory inventory differs: ' + directory)
            for name in expected:
                if time.monotonic() > deadline:
                    raise SourceViewError('source-view time limit exceeded')
                path = name if directory == '.' else directory + '/' + name
                info = os.stat(name, dir_fd=fd, follow_symlinks=False)
                if info.st_dev != root_device:
                    raise SourceViewError('view entry crosses filesystems: ' + path)
                if path in files:
                    entry = files[path]
                    mode = 0o555 if entry['git_mode'] == '100755' else 0o444
                    data = _read_regular(fd, name, entry['size'], mode, deadline)
                    if len(data) != entry['size'] or hashlib.sha256(data).hexdigest() != entry['sha256']:
                        raise SourceViewError('view file differs from its manifest: ' + path)
                elif path in directories:
                    if not stat.S_ISDIR(info.st_mode):
                        raise SourceViewError('view directory was replaced: ' + path)
                else:
                    raise SourceViewError('unexpected view entry: ' + path)
            if _stable(os.fstat(fd)) != _stable(before):
                raise SourceViewError('view directory changed while checking: ' + directory)
        finally:
            os.close(fd)


def _create(args, deadline: float) -> dict:
    repo, manifest = _manifest(args.repository, args.revision, args.source_path, args.roots, deadline)
    receipt = _canonical(manifest)
    if len(receipt) > MAX_RECEIPT_BYTES:
        raise SourceViewError('receipt exceeds its size limit')
    output = Path(args.output).absolute()
    if output.name in ('', '.', '..'):
        raise SourceViewError('output must name a new bundle')
    parent, pfd = _private_parent(output)
    try:
        os.mkdir(output.name, 0o700, dir_fd=pfd)
        bundle = os.open(output.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=pfd)
        try:
            os.fchmod(bundle, 0o700)
            os.mkdir('view', 0o700, dir_fd=bundle)
            view = os.open('view', os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=bundle)
            try:
                for directory in sorted((p for p in manifest['directories'] if p != '.'),
                                        key=lambda p: (p.count('/'), p)):
                    if time.monotonic() > deadline:
                        raise SourceViewError('source-view time limit exceeded')
                    parent_path, _, name = directory.rpartition('/')
                    fd = _directory_fd(view, parent_path or '.')
                    try:
                        os.mkdir(name, 0o700, dir_fd=fd)
                    finally:
                        os.close(fd)
                for path, entry in manifest['files'].items():
                    if time.monotonic() > deadline:
                        raise SourceViewError('source-view time limit exceeded')
                    data = _blob(repo, entry['git_oid'], entry['size'], deadline)
                    if hashlib.sha256(data).hexdigest() != entry['sha256']:
                        raise SourceViewError('Git blob changed during materialization')
                    parent_path, _, name = path.rpartition('/')
                    fd = _directory_fd(view, parent_path or '.')
                    try:
                        out = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC,
                                      0o600, dir_fd=fd)
                        try:
                            _write_all(out, data, deadline)
                            os.fchmod(out, 0o555 if entry['git_mode'] == '100755' else 0o444)
                            os.fsync(out)
                        finally:
                            os.close(out)
                    finally:
                        os.close(fd)
                for directory in sorted(manifest['directories'], key=lambda p: (-p.count('/'), p == '.', p)):
                    if time.monotonic() > deadline:
                        raise SourceViewError('source-view time limit exceeded')
                    fd = _directory_fd(view, directory)
                    try:
                        os.fchmod(fd, 0o555)
                    finally:
                        os.close(fd)
                _verify_view(view, manifest, deadline)
            finally:
                os.close(view)
            fd = os.open('.receipt.pending', os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC,
                         0o600, dir_fd=bundle)
            try:
                _write_all(fd, receipt, deadline)
                os.fchmod(fd, 0o444)
                os.fsync(fd)
            finally:
                os.close(fd)
            before = os.fstat(bundle)
            current = os.stat(output.name, dir_fd=pfd, follow_symlinks=False)
            if (before.st_dev, before.st_ino) != (current.st_dev, current.st_ino):
                raise SourceViewError('bundle pathname changed during creation')
            _check_parent(parent, pfd)
            # A linked pending receipt is not accepted: verification requires
            # exactly two bundle entries and a one-link regular receipt. Once
            # the pending name is removed, no later validation remains.
            os.link('.receipt.pending', 'receipt.json', src_dir_fd=bundle, dst_dir_fd=bundle,
                    follow_symlinks=False)
            os.unlink('.receipt.pending', dir_fd=bundle)
        finally:
            os.close(bundle)
    finally:
        os.close(pfd)
    return {'bundle': str(parent / output.name), 'classification': CLASSIFICATION,
            'revision': args.revision, 'receipt_sha256': hashlib.sha256(receipt).hexdigest()}


def _reject_duplicate_pairs(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise SourceViewError('receipt contains duplicate keys')
        result[key] = value
    return result


def _verify(args, deadline: float) -> dict:
    if not re.fullmatch(r'[0-9a-f]{64}', args.receipt_sha256):
        raise SourceViewError('receipt digest must be a full lowercase SHA-256')
    bundle_path = Path(args.bundle).absolute()
    parent, pfd = _private_parent(bundle_path)
    try:
        bundle = os.open(bundle_path.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=pfd)
        try:
            before = os.fstat(bundle)
            if _names(bundle, 2) != ['receipt.json', 'view']:
                raise SourceViewError('bundle must contain exactly a receipt and view')
            receipt = _read_regular(bundle, 'receipt.json', MAX_RECEIPT_BYTES, 0o444, deadline)
            digest = hashlib.sha256(receipt).hexdigest()
            if digest != args.receipt_sha256:
                raise SourceViewError('receipt digest does not match the caller-provided digest')
            try:
                decoded = json.loads(receipt, object_pairs_hook=_reject_duplicate_pairs)
            except (UnicodeError, json.JSONDecodeError) as exc:
                raise SourceViewError('invalid receipt JSON') from exc
            if (not isinstance(decoded, dict) or set(decoded) != {'format', 'classification', 'selection_policy', 'object_format',
                    'revision', 'source_path', 'roots', 'directories', 'files'} or
                    type(decoded['format']) is not int or decoded['format'] != 1 or
                    decoded['classification'] != CLASSIFICATION or decoded['selection_policy'] != 'compiler-markdown-v1' or
                    decoded['revision'] != args.revision or
                    not isinstance(decoded['roots'], list) or _canonical(decoded) != receipt):
                raise SourceViewError('receipt is not a canonical diagnostic source-view receipt')
            _, expected = _manifest(args.repository, args.revision, decoded['source_path'], decoded['roots'], deadline)
            if decoded != expected:
                raise SourceViewError('receipt differs from the selected Git commit')
            view = os.open('view', os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=bundle)
            try:
                _verify_view(view, expected, deadline)
            finally:
                os.close(view)
            after = os.fstat(bundle)
            current = os.stat(bundle_path.name, dir_fd=pfd, follow_symlinks=False)
            if _stable(before) != _stable(after) or (after.st_dev, after.st_ino) != (current.st_dev, current.st_ino):
                raise SourceViewError('bundle changed while verifying')
            _check_parent(parent, pfd)
        finally:
            os.close(bundle)
    finally:
        os.close(pfd)
    return {'bundle': str(parent / bundle_path.name), 'classification': CLASSIFICATION,
            'revision': args.revision, 'receipt_sha256': digest}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='command', required=True)
    create = sub.add_parser('create', help='create a new diagnostic bundle')
    create.add_argument('--repository', required=True)
    create.add_argument('--revision', required=True)
    create.add_argument('--source-path', required=True)
    create.add_argument('--root', dest='roots', action='append', required=True)
    create.add_argument('--output', required=True)
    verify = sub.add_parser('verify', help='check a bundle against Git and a separately retained receipt digest')
    verify.add_argument('--repository', required=True)
    verify.add_argument('--revision', required=True)
    verify.add_argument('--bundle', required=True)
    verify.add_argument('--receipt-sha256', required=True)
    args = parser.parse_args(argv)
    try:
        _capabilities()
        result = _create(args, time.monotonic() + TIME_LIMIT_SECONDS) if args.command == 'create' else \
                 _verify(args, time.monotonic() + TIME_LIMIT_SECONDS)
    except (SourceViewError, OSError, UnicodeError, ValueError) as exc:
        print('source-view: ' + str(exc), file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == '__main__':
    sys.exit(main())
