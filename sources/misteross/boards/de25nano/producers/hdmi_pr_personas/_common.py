"""Shared path constants and file-location loader for per-persona HDMI+PR modules."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import sys

BOARD = Path(__file__).resolve().parents[2]
SHELL_RTL = BOARD / "hdmi_pr_shell"
MISTEROSS = BOARD.parents[1]
ROOT = BOARD.parents[3]


def ensure_misteross_on_path() -> None:
    """Ensure MISTEROSS is on sys.path for board/script imports."""
    root = str(MISTEROSS)
    if root not in sys.path:
        sys.path.insert(0, root)


def load(path: Path, name: str):
    """Load a Python module from path via spec_from_file_location."""
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise ImportError(f"cannot load module {name!r} from {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def repo_rel(path: str) -> str:
    """Strip the leading sources/misteross/ prefix when present."""
    prefix = "sources/misteross/"
    return path[len(prefix):] if path.startswith(prefix) else path
