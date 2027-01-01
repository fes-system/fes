#!/usr/bin/env python3
"""Shared routing and safety rules for Powerboat's DE25 HIL automation."""

from __future__ import annotations

from pathlib import Path
import re


_NON_DEPLOYED = re.compile(r"(^docs/|\.md$|^tests?/|/_test\.|_test\.(?:go|py|c|cc|cpp|sv|v)$|/test_|^sources/libmister-runtime/tests/)", re.I)
# fes.pcp5 is registered only for de25-nano in config/core-recipes.toml, so its
# core tree routes to D25 directly; dual-board cores keep A/B routing.
# The Linux runtime (libmister-runtime) is a DE25 kit path even when the file
# name has no "de25". Bare-metal FesOS stays in _FESOS_DEPLOYED.
_D25_DEPLOYED = re.compile(
    r"(^image/de25-nano/|^platform/.*de25|^sources/misteross/boards/de25nano/|"
    r"^sources/misteross/cores/fes-pcp5/|^sources/misteross/cores/[^/]+/fes/|"
    r"^sources/mister-packages/.*de25|^sources/libmister-runtime/|"
    r"^sources/FogCast/.*de25)", re.I
)
_FESOS_DEPLOYED = re.compile(r"^platform/embedded/", re.I)


def fesos_path(path: str) -> bool:
    """True for deployed bare-metal FesOS paths under ``platform/embedded/``."""
    return not _NON_DEPLOYED.search(path) and bool(_FESOS_DEPLOYED.search(path))


def kit_target(paths: list[str], labels: list[str] | None = None) -> str | None:
    """Return D25 for deployed DE25 work, otherwise preserve A/B routing."""
    labels = labels or []
    if any(label.startswith("core:de25-") for label in labels):
        return "D25"
    deployed = [p for p in paths if not _NON_DEPLOYED.search(p)]
    if any(_D25_DEPLOYED.search(p) or _FESOS_DEPLOYED.search(p) for p in deployed):
        return "D25"
    return None


def de25_producer(paths: list[str], labels: list[str] | None = None) -> str | None:
    """Return the seal selection for a D25 pull request.

    The poller always asks for ``de25:pr``. The exact head's
    ``scripts/de25_seal_plan.py`` then keeps the cores the diff directly
    targets (one model each, capped) and does not fan a shared file out
    across the fleet. ``de25:auto`` and ``de25:all`` stay available to the
    nightly sealer; this function does not return them. A ``core:de25-all``
    label is not a full-fleet seal. Pure bare-metal FesOS paths
    (``platform/embedded/``) build ``UPLOAD.BIN`` directly instead of a
    Quartus core seal, so they return ``None``.
    """
    labels = labels or []
    if any(label.startswith("core:de25-") for label in labels):
        return "de25:pr"
    deployed = [p for p in paths if not _NON_DEPLOYED.search(p)]
    if any(_D25_DEPLOYED.search(p) and not _FESOS_DEPLOYED.search(p) for p in deployed):
        return "de25:pr"
    return None


def build_dir(builds_root, pr, head):
    """``builds/<pr>-<sha8>`` for one exact head, matching de25-seal-auto.sh."""
    return Path(builds_root) / f"{pr}-{str(head)[:8]}"


def seal_result_is_complete(path) -> bool:
    """True when ``seal.result`` starts with a finished ``DONE`` or ``FAIL`` line.

    ``FAIL CANCELLED`` counts. The ``RUNNING`` marker written before a build,
    and before the 3090 license fallback re-invokes the sealer, does not.
    """
    file = Path(path)
    if not file.is_file():
        return False
    lines = file.read_text().splitlines()
    if not lines:
        return False
    return lines[0].startswith(("DONE", "FAIL"))


def needs_seal(builds_root, pr, head) -> bool:
    """False once ``seal.result`` is a finished DONE or FAIL line.

    A cancel, a failure, and a finished seal are all results. The poller must
    not set ``seal_producer`` again for that head. An in-progress ``RUNNING``
    marker does not block.
    """
    return not seal_result_is_complete(build_dir(builds_root, pr, head) / "seal.result")


def arm_seal(entry: dict, builds_root) -> dict:
    """Set ``seal_producer`` to ``de25:pr``, or leave it unset when a result exists.

    Clears a producer that was already written for a head whose ``seal.result``
    is present, so a later poll does not queue that seal again.
    """
    pr = entry.get("pr", entry.get("number"))
    head = entry.get("head", entry.get("sha"))
    if pr is None or not head:
        raise ValueError("queue entry needs pr and head")
    if not needs_seal(builds_root, pr, head):
        entry.pop("seal_producer", None)
        entry["seal_skipped"] = "seal.result already exists"
        return entry
    selection = de25_producer(list(entry.get("paths") or []), list(entry.get("labels") or []))
    if selection:
        entry["seal_producer"] = selection
    else:
        entry.pop("seal_producer", None)
    return entry


def selected_kits(target: str | None) -> tuple[str, ...]:
    """DE25 work stays on a DE25 kit; DE10 work stays on a DE10 kit.

    The returned names are the historical dispatcher ids. Any kit of that
    type can run the job; runners still hard-code one board until they take
    a kit argument.
    """
    return ("D25",) if target == "D25" else ("B", "A")


def recovery_write_allowed(expected_serial: str, observed_serial: str,
                           expected_target: str, observed_target: str,
                          device: str, expected_media_identity: str,
                          device_serial: str) -> bool:
    """Gate a J8G card write on that board's serial and media identity.

    CBL is a separate DE25 kit. This guard stays bound to J8G until the
    runner takes a kit argument, and it must not write a card that identifies
    as CBL.
    """
    return (expected_serial == "TRWU8J8G" and observed_serial == expected_serial
            and expected_target == "de25-j8g" and observed_target == expected_target
            and bool(device) and device.startswith("/dev/disk/by-id/")
            and bool(expected_media_identity)
            and expected_media_identity in device
            and expected_media_identity in device_serial
            and "TRWU8J8G" in device_serial and "TRWU8CBL" not in device_serial)
