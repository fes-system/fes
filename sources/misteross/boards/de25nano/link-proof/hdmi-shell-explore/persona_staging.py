"""Thin dynamic dispatcher for non-idle HDMI PR persona staging."""
from __future__ import annotations

import importlib.util
from pathlib import Path

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent.parent
SHELL_RTL = BOARD / "hdmi_pr_shell"
MISTEROSS = BOARD.parents[1]
ROOT = BOARD.parents[3]

_REGISTRY_MODULE = None


def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise ImportError(f"cannot load module {name!r} from {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _registry():
    global _REGISTRY_MODULE
    if _REGISTRY_MODULE is None:
        _REGISTRY_MODULE = load(
            BOARD / "producers/hdmi_pr_shell_personas.py",
            "de25_hdmi_pr_shell_personas_registry",
        )
    return _REGISTRY_MODULE


def __getattr__(name: str):
    if name.startswith("stage_") and name.endswith("_sources"):
        pid = name[len("stage_"):-len("_sources")]
        try:
            return _registry().persona_module(pid).stage_sources
        except KeyError as exc:
            raise AttributeError(name) from exc
    if name.startswith("retarget_"):
        for mod in _registry().iter_persona_modules():
            fn = getattr(mod, name, None)
            if fn is not None:
                return fn
    raise AttributeError(name)
