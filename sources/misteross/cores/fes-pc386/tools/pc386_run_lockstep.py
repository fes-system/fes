#!/usr/bin/env python3
"""Run the unchanged stock full suite with one private output directory."""
import argparse
import json
import os
import stat
from pathlib import Path
import sys
import tempfile

ROOT = Path(__file__).absolute().parents[3]
if ROOT.resolve() != ROOT:
    raise SystemExit('pc386 source root must not traverse a symlink')


def _require_regular_source(relative: str) -> Path:
    expected = ROOT / relative
    current = ROOT
    parts = expected.relative_to(ROOT).parts
    for index, part in enumerate(parts):
        current = current / part
        if current.is_symlink() or (not current.is_file() if index == len(parts) - 1 else not current.is_dir()):
            raise ValueError('lockstep runner must be regular and non-symlinked')
    return expected


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True, type=Path)
    args, suite_args = parser.parse_known_args()
    output = args.output.absolute()
    parent = ROOT / 'build/sim/fes-i386-lockstep-runs'
    if (output.parent != parent or not output.name.startswith('run-') or output.is_symlink()
            or not output.is_dir() or output.resolve() != output or any(output.iterdir())):
        raise ValueError('lockstep output must be a fresh private run directory')
    expected = _require_regular_source('scripts/test_fes_i386_lockstep.py')
    i486_expected = _require_regular_source('scripts/test_fes_i486_lockstep.py')
    metadata = output.lstat()
    if metadata.st_uid != os.getuid() or stat.S_IMODE(metadata.st_mode) & 0o077:
        raise ValueError('lockstep run directory must be private and owned by this user')
    sys.path.insert(0, str(ROOT))
    from scripts import test_fes_i386_lockstep as suite
    if Path(suite.__file__).resolve() != expected:
        raise ValueError('lockstep runner differs from the selected stock source')
    # The stock helpers otherwise share mutable build trees across runs and
    # delete stale oracle inputs. Keep both oracle and corpus private too.
    suite.OUTPUT = output
    suite.oracle.BUILD = output / 'oracle'
    suite.vectors.OUTPUT = output / 'vectors'
    sys.argv = [str(expected), *suite_args]
    status = suite.main()
    if status:
        return status
    from scripts import test_fes_i486_lockstep as i486_suite
    if Path(i486_suite.__file__).resolve() != i486_expected:
        raise ValueError('486 lockstep runner differs from the selected stock source')
    i486_output = output / 'i486'
    i486_suite.OUTPUT = i486_output
    i486_suite.oracle.BUILD = output / 'oracle'
    i486_suite.oracle.OUTPUT = output / 'oracle/bin-level4'
    sys.argv = [str(i486_expected), '--identity', '486sx', *suite_args]
    status = i486_suite.main()
    if status:
        return status
    report_path = output / 'report.json'
    i486_report_path = i486_output / 'report.json'
    report = json.loads(report_path.read_text(encoding='utf-8'))
    report['i486'] = json.loads(i486_report_path.read_text(encoding='utf-8'))
    fd, tmp_name = tempfile.mkstemp(prefix='.report-', dir=output)
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, 'w', encoding='utf-8') as stream:
            stream.write(json.dumps(report, indent=2) + '\n')
        tmp_path.replace(report_path)
    finally:
        if tmp_path.exists():
            tmp_path.unlink()
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
