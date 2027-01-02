"""Share immutable run inputs without giving a run a writable private copy.

Quartus TimeQuest refreshes a few report caches in the project it opens, so a
review still needs a private directory. Every other fitted byte is a read-only
hardlink of the original fit. The locked vendor archive is published once per
content hash and hardlinked into each run. A run cannot edit those shared
bytes: the cache and the hardlinked fit files are mode 0444.
"""
from __future__ import annotations

import errno
import fcntl
import hashlib
import os
from pathlib import Path
import shutil
import stat

# TimeQuest refreshes these report caches in the project it opens. Dreamcast
# wet review already treats exactly these four names as the writable set.
TIMEQUEST_CACHE_NAMES = frozenset({
    'report.cmp.model', 'report.cmp.rdb', 'report.taw.model', 'report.taw.rdb',
})
READ_ONLY_FILE = 0o444
HOST_RUN_CACHE = Path('/data/projects/fes-quartus/share-cache')


def sha256_file(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def timequest_writable(path, root):
    """Whether TimeQuest may rewrite this fitted file in a private query tree."""
    path, root = Path(path), Path(root)
    try:
        relative = path.relative_to(root)
    except ValueError:
        return False
    return 'qdb' in relative.parts and (
        path.name in TIMEQUEST_CACHE_NAMES or path.name.startswith('report.'))


def share_cache(near):
    """Directory for content-hash caches on the same filesystem as *near*."""
    near = Path(near)
    anchor = near if near.exists() else near.parent
    device = anchor.stat().st_dev
    override = os.environ.get('FES_RUN_SHARE_CACHE')
    candidates = []
    if override:
        candidates.append(Path(override))
    toolchain = os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or os.environ.get('CACHE_ROOT')
    if toolchain:
        candidates.append(Path(toolchain) / 'run-share')
    try:
        if HOST_RUN_CACHE.parent.is_dir() and anchor.resolve().is_relative_to(HOST_RUN_CACHE.parent.resolve()):
            candidates.append(HOST_RUN_CACHE)
    except (OSError, ValueError):
        pass
    for candidate in candidates:
        try:
            candidate.mkdir(parents=True, exist_ok=True)
            if candidate.stat().st_dev == device:
                return candidate
        except OSError:
            continue
    fallback = (anchor if anchor.is_dir() else anchor.parent) / '.fes-run-share'
    fallback.mkdir(parents=True, exist_ok=True)
    return fallback


def _publish_readonly(source, cached):
    cached = Path(cached)
    cached.parent.mkdir(parents=True, exist_ok=True)
    lock_path = cached.parent / (cached.name + '.lock')
    with lock_path.open('a+b') as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        if cached.is_file() and not cached.is_symlink() and sha256_file(cached) == sha256_file(source):
            cached.chmod(READ_ONLY_FILE)
            return cached
        temporary = cached.parent / (cached.name + '.tmp')
        shutil.copyfile(source, temporary)
        temporary.chmod(READ_ONLY_FILE)
        os.replace(temporary, cached)
        cached.chmod(READ_ONLY_FILE)
        return cached


def retain_vendor_archive(source, destination):
    """Keep *destination* as a read-only hardlink of the content-hash cache."""
    source, destination = Path(source), Path(destination)
    if not source.is_file() or source.is_symlink():
        raise ValueError('vendor ZIP must be a regular file')
    digest = sha256_file(source)
    cached = share_cache(destination.parent) / 'vendor' / digest / 'vendor.zip'
    published = _publish_readonly(source, cached)
    if destination.exists() or destination.is_symlink():
        raise FileExistsError(destination)
    try:
        os.link(published, destination)
    except OSError as error:
        if error.errno != errno.EXDEV:
            raise
        shutil.copyfile(published, destination)
    destination.chmod(READ_ONLY_FILE)
    if sha256_file(destination) != digest:
        raise ValueError('retained vendor ZIP differs from the selected archive')
    return destination


def share_query_tree(source, destination):
    """Materialize a TimeQuest query tree that shares read-only fitted bytes.

    Directories are private. Regular files are hardlinked from *source* and
    made read-only, except the TimeQuest report caches, which are private
    writable copies. Symlinks and other types are refused.
    """
    source, destination = Path(source), Path(destination)
    if destination.exists() or destination.is_symlink():
        raise FileExistsError(destination)
    destination.mkdir(parents=True)
    for dirpath, dirnames, filenames in os.walk(source, followlinks=False):
        current = Path(dirpath)
        relative = current.relative_to(source)
        target_dir = destination / relative
        for name in dirnames:
            child = current / name
            if child.is_symlink() or not child.is_dir():
                raise ValueError('fitted query tree refuses a linked directory: ' + str(child))
            (target_dir / name).mkdir()
        for name in filenames:
            src = current / name
            dst = target_dir / name
            info = src.lstat()
            if not stat.S_ISREG(info.st_mode):
                raise ValueError('fitted query tree refuses a non-regular file: ' + str(src))
            if timequest_writable(src, source):
                shutil.copyfile(src, dst)
                dst.chmod(stat.S_IMODE(info.st_mode) | 0o200)
                continue
            try:
                os.link(src, dst)
            except OSError as error:
                if error.errno != errno.EXDEV:
                    raise
                shutil.copyfile(src, dst)
            else:
                src.chmod(READ_ONLY_FILE)
            dst.chmod(READ_ONLY_FILE)
    return destination
