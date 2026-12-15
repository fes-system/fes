"""Committed inputs for Dreamcast diagnostics that admit one historical fit."""
from pathlib import Path
import subprocess

MODULE = Path(__file__).resolve().parents[1]
CITY_FIELD_FIT = "0944a43ccd64d1c0f93cb89bf11ddb1f6e9d21b1"
COPY_PUBLISH = "1e018182567e6d98b0f6899fe258c0e65fd54c31"


def fitted_source(path, *, revision=CITY_FIELD_FIT):
    relative = path.relative_to(MODULE).as_posix()
    return subprocess.check_output(
        ["git", "show", f"{revision}:sources/misteross/{relative}"],
        cwd=MODULE,
    )
