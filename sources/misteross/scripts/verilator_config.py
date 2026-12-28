"""Verilator lint configuration files for the Verilator that is installed.

A Verilator rejects a configuration file that names a lint rule it does not
know. The PC/XT files name PROCASSINIT, new in 5.054, and SIMILARNAME, which
5.032 lacks too. For a release that lacks a rule the file names, the file is
passed as a copy without that rule's lines.
"""
from pathlib import Path
import functools
import re
import subprocess
import sys

# Fleet hosts queue Verilator compiles; --version probes stay unleased.
_SCRIPTS = Path(__file__).resolve().parent
if str(_SCRIPTS.parent) not in sys.path:
    sys.path.insert(0, str(_SCRIPTS.parent))
try:
    from scripts import verilator_tools as _verilator_lease  # noqa: F401
except ImportError:
    _verilator_lease = None

RULE = re.compile(r'^\s*lint_(?:off|on)\s+-rule\s+(\w+)')


@functools.lru_cache(maxsize=None)
def knows(verilator: str, rule: str) -> bool:
    """Whether this Verilator recognizes the lint rule."""
    try:
        result = subprocess.run([verilator, f'-Wno-{rule}', '--version'], stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, timeout=30, check=False)
    except OSError:  # No such Verilator: the run that uses it reports that.
        return True
    return result.returncode == 0


def config(verilator: str, path: Path, build: Path) -> str:
    """The configuration file to pass: path itself, or its copy in build
    without the controls of rules this Verilator would reject. Building a
    command line must not need the file or the Verilator to exist."""
    path = Path(path)
    if not path.is_file():  # Verilator reports a missing file itself.
        return str(path)
    lines = path.read_text().splitlines(keepends=True)
    kept = [line for line in lines if not (match := RULE.match(line)) or knows(verilator, match.group(1))]
    if kept == lines:
        return str(path)
    build = Path(build)
    build.mkdir(parents=True, exist_ok=True)
    copy = build / f'{path.stem}.filtered{path.suffix}'
    copy.write_text(''.join(kept))
    return str(copy)
