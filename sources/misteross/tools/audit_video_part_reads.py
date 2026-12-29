#!/usr/bin/env python3
"""Record diagnostic Python and compiler source reads of a video-part build.

Run the selected producer unchanged.  The logs are observations, not an
exhaustive source closure or hardware qualification; see core-key-narrowing.md.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys


def producers(root: Path) -> dict[str, str]:
    """Every scripts/build_<family>_video_part.py of the observed source tree."""
    return {path.name.removeprefix('build_').removesuffix('_video_part.py').replace('_', '-'): path.name
            for path in (root / 'scripts').glob('build_*_video_part.py')}


def _inside(path: Path, root: Path) -> bool:
    return path == root or root in path.parents


def _identity_enumeration_read() -> bool:
    """Recognize the existing closure hasher without changing its behavior."""
    audit = sys.modules.get('scripts.compiler_read_audit')
    exporter = sys.modules.get('scripts.export_core_package')
    reader = getattr(audit, 'read_execution_data', None)
    closure = getattr(exporter, 'source_input_closure', None)
    if not hasattr(reader, '__code__') or not hasattr(closure, '__code__'):
        return False
    reader_code, closure_code = reader.__code__, closure.__code__
    saw_reader = saw_closure = False
    frame = sys._getframe(1)
    while frame is not None:
        saw_reader |= frame.f_code is reader_code
        saw_closure |= frame.f_code is closure_code
        if saw_reader and saw_closure:
            return True
        frame = frame.f_back
    return False


def _source_event(event: str, args: tuple, root: Path) -> dict | None:
    """Describe a Python audit event without claiming the operation succeeded."""
    if event == 'open':
        path, _mode, flags = args
        if isinstance(flags, int) and flags & os.O_ACCMODE == os.O_WRONLY:
            return None
        kind = 'read'
    elif event in ('os.listdir', 'os.scandir'):
        path = args[0] if args else '.'
        kind = 'list'
    else:
        return None
    if isinstance(path, int):
        fd = path
        try:
            path = os.readlink('/proc/self/fd/' + str(fd))
        except OSError:
            return {'event': 'unresolved-fd', 'fd': fd}
        # Pipes, sockets and anonymous inodes are not filesystem paths.
        if not os.path.isabs(path):
            return {'event': 'unresolved-fd', 'fd': fd, 'target': path}
    try:
        lexical = Path(os.path.abspath(os.fsdecode(path or '.')))
        resolved = lexical.resolve()
    except (TypeError, ValueError, OSError, RuntimeError):
        return {'event': 'unresolved-path', 'path': repr(path)}
    if _inside(resolved, root):
        relative = resolved.relative_to(root)
        if relative.parts and relative.parts[0] == 'build':
            return None
        record = {'event': kind, 'path': relative.as_posix()}
        if lexical != resolved:
            record['alias'] = str(lexical)
        return record
    if _inside(lexical, root):
        relative = lexical.relative_to(root)
        if relative.parts and relative.parts[0] == 'build':
            return None
        return {'event': kind, 'path': relative.as_posix(),
                'resolved_outside_root': str(resolved)}
    return None


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--producer', required=True, help='family, as in build_<family>_video_part.py')
    parser.add_argument('--root', type=Path, required=True, help='misteross source tree')
    parser.add_argument('--output', type=Path, required=True, help='new directory outside the source tree')
    parser.add_argument('producer_args', nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)
    arguments = args.producer_args[1:] if args.producer_args[:1] == ['--'] else args.producer_args
    # Both producer CLIs use argparse's default long-option abbreviation.
    # Reject every abbreviation as well as the full spelling, with or without
    # a value, so the observed source cannot differ from the producer root.
    if any(option.startswith('--') and len(option) > 2 and '--root'.startswith(option)
           for option in (value.split('=', 1)[0] for value in arguments)):
        parser.error('pass the source root only to the observer')
    for name in ('FES_SOURCE_CLOSURE_BROAD', 'FES_SOURCE_CLOSURE_RECORD_ONLY', 'FES_SOURCE_CLOSURE_AUDIT'):
        if os.environ.get(name) == '1':
            parser.error(f'unset {name}; this observer does not relax producer checks')
    root = args.root.resolve(strict=True)
    known = producers(root)
    if args.producer not in known:
        parser.error('selected producer is missing from source tree')
    script = root / 'scripts' / known[args.producer]
    script_sha256 = hashlib.sha256(script.read_bytes()).hexdigest()
    revision = subprocess.run(['git', '-C', str(root), 'rev-parse', '--verify', 'HEAD'],
                              capture_output=True, text=True, check=False)
    head = revision.stdout.strip() if revision.returncode == 0 else None
    output = args.output.absolute()
    if _inside(output.resolve(), root):
        parser.error('output must be outside the source tree')
    try:
        output.mkdir(mode=0o700)
    except OSError as exc:
        parser.error(f'cannot create new output directory: {exc}')
    python_record = output / 'python-reads.jsonl'
    compiler_record = output / 'compiler-reads.jsonl'
    fd = os.open(python_record, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    compiler_fd = os.open(compiler_record, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    os.close(compiler_fd)

    enabled = True

    def observe(event, event_args):
        if not enabled:
            return
        row = _source_event(event, event_args, root)
        if row is not None:
            if row['event'] == 'read' and _identity_enumeration_read():
                row['purpose'] = 'identity-enumeration'
            os.write(fd, (json.dumps(row, sort_keys=True) + '\n').encode())

    # The existing compiler tracer records separately after every tool run.
    # Python's audit hook cannot see native raw syscalls or establish success.
    os.environ['FES_SOURCE_READ_RECORD'] = str(compiler_record)
    os.chdir(root)
    sys.path.insert(0, str(root))
    sys.argv = [str(script), '--root', str(root), *arguments]
    status = 'failed'
    sys.addaudithook(observe)
    try:
        runpy.run_path(str(script), run_name='__main__')
        status = 'completed'
    except SystemExit as exc:
        if exc.code in (None, 0):
            status = 'completed'
        raise
    finally:
        enabled = False
        os.fsync(fd)
        os.close(fd)
        (output / 'result.json').write_text(json.dumps({
            'producer': args.producer,
            'root': str(root),
            'head': head,
            'producer_sha256': script_sha256,
            'producer_args': arguments,
            'status': status,
            'python_events': 'attempted opens and listings; native syscalls and dir_fd-relative paths may be incomplete',
            'compiler_events': 'existing successful traced compiler reads and listings',
        }, sort_keys=True) + '\n')


if __name__ == '__main__':
    main()
