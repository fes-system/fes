"""Share immutable run inputs without giving a run a writable private copy.

Quartus TimeQuest refreshes a few report caches in the project it opens, and
Quartus EDA updates a small set of diagnostic databases, so a review still
needs a private directory. Every other fitted byte is a read-only hardlink of
the original fit. The locked vendor archive is published once per content hash
in a host-level cache and hardlinked into each run. A run cannot edit those
shared bytes: the cache and the hardlinked fit files are mode 0444.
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
# Quartus EDA updates these diagnostic databases in a private fitted copy.
# controller_eda_binding already permits those two names to change.
EDA_DIAGNOSTIC_NAMES = frozenset({
    'runlog.db', 'golden_top.eda.qmsgdb',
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


def query_writable(path, root):
    """Whether a query or EDA tree needs a private writable copy of this file."""
    if timequest_writable(path, root):
        return True
    path, root = Path(path), Path(root)
    try:
        relative = path.relative_to(root)
    except ValueError:
        return False
    return 'qdb' in relative.parts and path.name in EDA_DIAGNOSTIC_NAMES


def _inside(path, root):
    try:
        Path(path).resolve().relative_to(Path(root).resolve())
        return True
    except (OSError, ValueError):
        return False


def _usable_cache(candidate, device, near):
    candidate = Path(candidate)
    if _inside(candidate, near):
        return False
    try:
        candidate.mkdir(parents=True, exist_ok=True)
        return candidate.stat().st_dev == device
    except OSError:
        return False


def share_cache(near):
    """Host-level content-hash cache on the same filesystem as *near*.

    The cache never lives inside the run directory passed as *near*.
    """
    near = Path(near)
    anchor = near if near.exists() else near.parent
    device = anchor.stat().st_dev
    candidates = []
    override = os.environ.get('FES_RUN_SHARE_CACHE')
    if override:
        candidates.append(Path(override))
    toolchain = os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or os.environ.get('CACHE_ROOT')
    if toolchain:
        candidates.append(Path(toolchain) / 'run-share')
    if HOST_RUN_CACHE.parent.is_dir():
        candidates.append(HOST_RUN_CACHE)
    xdg = os.environ.get('XDG_CACHE_HOME')
    candidates.append(Path(xdg) / 'fes' / 'run-share' if xdg
                      else Path.home() / '.cache' / 'fes' / 'run-share')
    candidates.append(Path('/var/tmp') / f'fes-run-share-{os.getuid()}')
    for candidate in candidates:
        if _usable_cache(candidate, device, near):
            return candidate
    # Same filesystem as the run, but beside sibling runs rather than inside one.
    fallback = anchor.parent / '.fes-run-share'
    if _usable_cache(fallback, device, near):
        return fallback
    raise OSError('no host-level run-share cache on the same filesystem as ' + str(anchor))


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
    made read-only, except TimeQuest report caches and EDA diagnostic
    databases, which are private writable copies. Symlinks and other types
    are refused.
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
            if query_writable(src, source):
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
