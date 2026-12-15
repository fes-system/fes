#!/usr/bin/env python3
"""Cap the Platform Designer Java heap during Quartus Pro IP generation.

Quartus Pro 26.3 documents ``qsys-generate --jvm-max-heap-size=<size>``
and the same flag on ``qsys-edit`` (Platform Designer command-line options
and "Specifying Additional Application Memory"; the documented default is
512m). A project compile does not call ``qsys-generate`` itself.
``quartus_ipgenerate`` and ``qsys-script`` launch that JVM, so the flag never
reaches it. The HotSpot launcher reads ``_JAVA_OPTIONS`` and
``JAVA_TOOL_OPTIONS``, which is how ``-Xmx<size>`` reaches the child. An
existing ``-Xmx`` in either variable is replaced; other options in the
variable are kept.

``FES_QSYS_JAVA_XMX`` selects the size. Unset means ``8g``. An empty value
means no cap: neither variable gains an ``-Xmx``, and ``qsys-generate`` is
not given ``--jvm-max-heap-size``. A Pro ``quartus_jobs.py run`` exports the
same variables for the whole job, so a shell script's ``quartus_ipgenerate``
inherits them. DE25 producers also apply them on the Platform Designer
subprocess, which is what a direct producer run uses.
"""
from __future__ import annotations

import os
from pathlib import Path
import re

ENV = "FES_QSYS_JAVA_XMX"
DEFAULT = "8g"
# Basenames of the Platform Designer tools. The Quartus-named one is matched
# by the part after the first underscore, so this module carries no leased
# program string: it never starts a process. The caller holds the lease.
_PLATFORM_DESIGNER = frozenset({
    "ipgenerate", "qsys-generate", "qsys-script", "qsys-edit",
})
_SIZE = re.compile(r"[1-9][0-9]*[mMgG]")
_XMX = re.compile(r"(?:^|\s)-Xmx\S+")


def heap_limit(environ: dict | None = None) -> str | None:
    """The configured heap cap, or None when the cap is off.

    Reads ``FES_QSYS_JAVA_XMX`` from ``environ`` (the process environment when
    omitted). Unset is the default ``8g``. Empty is no cap. Any other value
    must be a positive integer and a ``m`` or ``g`` unit, the form
    ``qsys-generate --jvm-max-heap-size`` accepts.
    """
    env = os.environ if environ is None else environ
    if ENV not in env:
        return DEFAULT
    value = env[ENV].strip()
    if value == "":
        return None
    if _SIZE.fullmatch(value) is None:
        raise ValueError(f"{ENV} must be empty or a size such as 8g or 8192m, not {value!r}")
    return value


def _with_xmx(existing: str, size: str) -> str:
    kept = " ".join(_XMX.sub(" ", existing).split())
    flag = f"-Xmx{size}"
    return f"{kept} {flag}" if kept else flag


def capped_environment(base: dict | None = None) -> dict:
    """A copy of ``base`` (or the process environment) with the heap cap applied.

    An empty ``FES_QSYS_JAVA_XMX`` returns that copy unchanged.
    """
    env = dict(os.environ if base is None else base)
    size = heap_limit(env)
    if size is None:
        return env
    for key in ("_JAVA_OPTIONS", "JAVA_TOOL_OPTIONS"):
        env[key] = _with_xmx(env.get(key, ""), size)
    return env


def _designer_program(argv0: str) -> str:
    name = Path(argv0).name
    head, sep, tail = name.partition("_")
    if head == "quartus" and sep and tail in _PLATFORM_DESIGNER:
        return tail
    return name


def launch(argv, env=None):
    """``(argv, env)`` for a child. Platform Designer commands receive the cap.

    ``qsys-generate`` also gains ``--jvm-max-heap-size`` when a cap is set and
    the command does not already carry one. Other commands are returned as
    given, including a passed environment, so a compile step is not rewritten.
    """
    argv = list(argv)
    name = _designer_program(str(argv[0])) if argv else ""
    if name not in _PLATFORM_DESIGNER:
        return argv, env
    size = heap_limit(os.environ if env is None else env)
    if (name == "qsys-generate" and size is not None
            and not any(str(item).startswith("--jvm-max-heap-size=") for item in argv)):
        argv.append(f"--jvm-max-heap-size={size}")
    if size is None and env is None:
        return argv, None
    return argv, capped_environment(None if env is None else dict(env))
