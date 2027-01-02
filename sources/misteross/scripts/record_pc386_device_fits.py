#!/usr/bin/env python3
"""Collect scripts/pc386_device_fit.py runs into a docs/validation record.

Reads each fit's own inputs.json, netlist.json, fit.json and timing.tsv and
writes the record's host.json, quartus.json, quartus-inputs.json and
timing.tsv. It copies figures; it never computes one, and it never puts a
figure from one device beside a figure from another.

  python3 scripts/record_pc386_device_fits.py --record docs/validation/<dated> \
      --fit cpu-de25=/abs/out/cpu-de25-61.44-s1 --fit cpu-de10=/abs/...
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import platform
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]


class RecordError(RuntimeError):
    pass


def _number(text: str) -> float | None:
    try:
        return float(text)
    except (TypeError, ValueError):
        return None


def read(path: Path) -> dict:
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError) as error:
        raise RecordError(f"cannot read {path}: {error}") from error


def revision_commit(value) -> str | None:
    """The commit a recorded revision names, or None when it names none.

    `fes_revision()` writes {"commit": "unknown"} when `git rev-parse` fails,
    which is what a tree copied to another host without a resolvable .git
    gives, and `--netlist-source self` stores that whole dict. Both shapes are
    truthy, so every consumer that asks "is there a revision?" must go through
    here rather than test the value itself: the first version of this fix
    taught one consumer that "unknown" is absent and left the other checking
    truthiness, which published copied-tree fits as provenance-validated by a
    second path.
    """
    commit = value.get("commit") if isinstance(value, dict) else value
    if not isinstance(commit, str) or commit == "unknown":
        return None
    return commit or None


def validation_gaps(entry: dict, fit: dict, inputs: dict) -> dict:
    """What a fit has not evidenced about itself.

    The absence of an error is not evidence that a check ran: a fit directory
    made before the envelope and clock-coverage checks existed carries neither.
    So each fit must show its real-pin count and both zero-valued TimeQuest
    coverage rows affirmatively, whether it passed or missed.
    """
    gaps = {name: fit[name] for name in ("timing_parse_error", "resource_parse_error",
                                         "clock_coverage_error") if fit.get(name)}
    netlist = fit.get("netlist") if isinstance(fit.get("netlist"), dict) else None
    if netlist is None:
        netlist = {}
    if netlist.get("reused") and not revision_commit(netlist.get("source_revision")):
        gaps["netlist_source_revision"] = (
            "a reused netlist with no stated source revision: its digest identifies the bytes "
            "and not where they came from, and the fitting checkout is not their source")
    if entry.get("real_pins") is None:
        gaps["real_pins"] = "no verified real-pin count"
    elif entry["real_pins"] != len(inputs["real_clocks"]):
        # Exactly, not at most: fewer real pins than real clocks means a clock
        # input went virtual or was removed, and a fit collected from before
        # the runner's equality check may never have been tested for it.
        gaps["real_pins"] = (f"{entry['real_pins']} real pins against "
                             f"{len(inputs['real_clocks'])} real clocks")
    rows = {name: (setup, hold) for name, setup, hold
            in (fit.get("unconstrained_clock_rows") or [])}
    if set(rows) != {"Illegal Clocks", "Unconstrained Clocks"}:
        gaps["clock_coverage"] = "no verified clock-coverage rows"
    elif any(int(setup) or int(hold) for setup, hold in rows.values()):
        gaps["clock_coverage"] = "TimeQuest reported unconstrained or illegal clocks"
    return gaps


def check_provenance_matches_inputs(output: Path, inputs: dict, provenance: dict) -> None:
    """Refuse a netlist.json that does not describe the bytes that were fitted.

    inputs.json holds the hash of what was copied into the project, which
    compile_project() verifies before Quartus starts. netlist.json holds where
    those bytes came from. They are two files, so a directory can hold a
    netlist.json from another run, and its source revision would then be
    published for a netlist it does not describe. A mismatch is refused, not
    qualified: there is no telling which of the two files is the stray.
    """
    fitted = inputs.get("netlist_sha256")
    if fitted is not None:
        recorded = (provenance.get("fitted_netlist") or {}).get("fitted_sha256")
        if recorded != fitted:
            raise RecordError(
                f"{output}: netlist.json describes fitted netlist {recorded} but inputs.json "
                f"records that {fitted} was fitted; the provenance is not this fit's")
        return
    # The direct-SystemVerilog flow has no netlist: the same question is asked
    # of the source files Quartus read, both as found and as fitted.
    for key in ("source_sha256", "fitted_source_sha256"):
        fitted, recorded = inputs.get(key), provenance.get(key)
        if not isinstance(fitted, dict) or not fitted or fitted != recorded:
            files = sorted(set(fitted or {}) | set(recorded or {})) if (
                isinstance(fitted, dict) and isinstance(recorded, dict)) else []
            differing = [f"{file}: netlist.json {recorded.get(file)}, inputs.json {fitted.get(file)}"
                         for file in files if recorded.get(file) != fitted.get(file)]
            raise RecordError(
                f"{output}: netlist.json and inputs.json disagree on {key} "
                f"({'; '.join(differing) or 'one of them records none'}); "
                "the provenance is not this fit's")


def collect(name: str, output: Path) -> dict:
    fit = read(output / "fit.json")
    inputs = read(output / "inputs.json")
    netlist_provenance = read(output / "netlist.json")
    check_provenance_matches_inputs(output, inputs, netlist_provenance)
    fit = dict(fit, netlist=netlist_provenance)
    entry = {
        "fit": name, "status": fit["status"], "top": fit["top"],
        "board": inputs["board"], "device": fit["device"], "family": fit["family"],
        "documented_device_alms": inputs["documented_device_alms"],
        "ram_block": inputs["ram_block"],
        "quartus": fit["quartus"]["release"], "quartus_edition": fit["quartus"]["edition"],
        "quartus_lock": fit["quartus"]["lock"], "seed": fit["seed"],
        "period_ns": fit["period_ns"], "clock_hz": inputs["clock_hz"],
        "real_clocks": inputs["real_clocks"], "virtual_port_count": inputs.get("virtual_port_count"),
        "virtual_port_count_as_run": inputs.get("virtual_port_count_as_run"),
        "virtual_port_count_note": inputs.get("virtual_port_count_note"),
        "real_pins": fit.get("real_pins"),
        "real_pins_note": fit.get("real_pins_note"),
        "unconstrained_clock_rows": fit.get("unconstrained_clock_rows"),
        "clock_coverage_note": fit.get("clock_coverage_note"),
        "host": fit.get("host") or inputs.get("host"),
        "fes_revision": inputs.get("fes_revision"),
        "source_clean": (inputs["fes_revision"].get("clean")
                         if isinstance(inputs.get("fes_revision"), dict) else None),
        "netlist": netlist_provenance,
        "classification": fit["classification"],
        "hardware_acceptance": fit["hardware_acceptance"],
        "programming_artifact": fit["programming_artifact"],
    }
    if "resources" in fit:
        entry["resources"] = fit["resources"]
        # Every fit's figures carry the evidence that its envelope was the
        # intended one and that the analysis covered every clock -- a passing
        # fit as much as a missed rung, since a fit whose VIRTUAL_PIN
        # assignments were ignored would pass while measuring something else.
        missing = validation_gaps(entry, fit, inputs)
        # A fit that stopped before the final report has counts from the route
        # or place stage. They are not a finished fit's figures and must not be
        # presented as unqualified ones.
        if missing and fit["status"] == "pass":
            entry["validation_errors"] = missing
            entry["resources_stage"] = (
                "passing fit without its own validation evidence ("
                + ", ".join(sorted(missing)) + "); figures are the fitter's but the envelope "
                "and clock coverage are not evidenced here")
        if "resources_stage" in fit:
            entry["resources_stage"] = fit["resources_stage"]
        elif fit["status"] != "pass":
            # A fit whose timing gate failed is a complete fit: its figures are
            # a finished fitter report, and only its verdict is a miss. Calling
            # that an incomplete fit would misdescribe a missing ladder rung,
            # whose area is exactly what a reader wants beside the ones that
            # closed.
            timing = fit.get("timing", {})
            # A missed rung is only a usable upper bound if its analysis
            # covered every clock and its envelope was the intended one. When
            # either check failed the runner leaves its error behind, and that
            # error must travel with the figures rather than be dropped while
            # the rung is published as a valid bound.
            if missing:
                entry["validation_errors"] = missing
                entry["resources_stage"] = (
                    "fit whose own validation did not complete ("
                    + ", ".join(sorted(missing))
                    + "); NOT usable as a timing bound or an area figure")
            elif timing.get("status") == "fail":
                entry["resources_stage"] = (
                    "complete fit; the timing gate failed, so this is a missed rung and not a "
                    "partial result")
            else:
                entry["resources_stage"] = "incomplete fit; stage not recorded"
    if "timing" in fit:
        entry["timing_status"] = fit["timing"].get("status")
        entry["corner_count"] = fit["timing"].get("corner_count")
        entry["fmax_estimate_by_corner"] = fit["timing"].get("fmax")
    if "error" in fit:
        entry["error"] = fit["error"]
    return entry


def timing_rows(name: str, output: Path, fit: dict) -> list[str]:
    """That fit's per-corner rows, prefixed with its name.

    A fit the record publishes as having timing -- a status, a corner count,
    per-corner slacks -- must have the rows those came from. Returning none
    silently would let the record carry a timing verdict with no evidence
    behind it, which is the shape of claim this record exists to avoid.
    """
    path = output / "timing.tsv"
    if not path.is_file():
        if "timing" in fit:
            raise RecordError(
                f"{name}: fit.json carries a timing result but {path} is missing, so the "
                "per-corner evidence behind it is not in the record")
        return []
    lines = path.read_text().splitlines()
    if len(lines) < 2:
        raise RecordError(f"{name}: {path} has a header and no rows")
    rows = [row for row in lines[1:] if row.strip()]
    # A truncated table is as misleading as a missing one, and a table can be
    # truncated in two directions: missing corners, or missing checks within a
    # corner. The verdict is published whole, so require both -- every recorded
    # corner present, and every corner carrying the same set of checks,
    # including the three the closure rests on.
    checks: dict[str, set[str]] = {}
    measured: dict[tuple[str, str], tuple[str, str, str]] = {}
    for row in rows:
        field = row.split("\t")
        # corner, hold_only, check, coverage, paths, worst_slack_ns, from, to
        if len(field) < 6:
            raise RecordError(f"{name}: {path} has a row with fewer than six fields: {row!r}")
        corner, check = field[0], field[2]
        # A duplicated (corner, check) row would be published while only the
        # last was compared against the verdict, so two different slacks for
        # one check could sit in the record with one of them unchecked.
        if (corner, check) in measured:
            raise RecordError(
                f"{name}: {path} has more than one row for corner {corner!r} check {check!r}; "
                "only one of them would be compared against the verdict")
        checks.setdefault(corner, set()).add(check)
        measured[(corner, check)] = (field[3], field[4], field[5])
    expected = (fit.get("timing") or {}).get("corner_count")
    if expected is not None and len(checks) != expected:
        raise RecordError(
            f"{name}: fit.json records a timing verdict over {expected} corner(s) but "
            f"{path} has rows for {len(checks)}; the table is truncated and the verdict "
            "would be published without the evidence for every corner")
    # fit.json is the authority on which analyses the verdict covers: the gate
    # writes one entry per analysis per corner. Match the rows against that,
    # not against each other -- a table truncated the SAME way at every corner
    # is self-consistent and still missing the evidence.
    declared = {entry["corner"]: (entry.get("analyses") or {})
                for entry in ((fit.get("timing") or {}).get("corners") or [])
                if entry.get("corner")}
    if declared:
        for corner, analyses in sorted(declared.items()):
            present = checks.get(corner)
            if present is None:
                raise RecordError(
                    f"{name}: fit.json records corner {corner!r} but {path} has no rows for it")
            names = set(analyses)
            if present != names:
                missing = sorted(names - present)
                extra = sorted(present - names)
                raise RecordError(
                    f"{name}: corner {corner!r} in {path} has checks {sorted(present)} where "
                    f"fit.json records {sorted(names)}"
                    + (f"; missing {missing}" if missing else "")
                    + (f"; unexpected {extra}" if extra else ""))
            # Names agreeing is not the rows agreeing. fit_timing.tcl can be
            # rerun against a retained project -- a workflow this method
            # documents -- which rewrites timing.tsv without touching
            # fit.json, so the two can carry different numbers for the same
            # check. Compare the values the verdict was computed from.
            for check, recorded in sorted(analyses.items()):
                coverage, paths, slack = measured[(corner, check)]
                for label, want, got in (("coverage", recorded.get("coverage"), coverage),
                                         ("paths", recorded.get("paths"), paths),
                                         ("worst_slack_ns", recorded.get("worst_slack_ns"), slack)):
                    if want is None:
                        continue
                    # Numeric equality is a fallback for formatting ("1" vs
                    # "1.0"), not a licence to ignore a mismatch of words: it
                    # only applies when BOTH sides parse as numbers.
                    a, b = _number(got), _number(str(want))
                    same = (a == b) if (a is not None and b is not None) else (str(want) == got)
                    if not same:
                        raise RecordError(
                            f"{name}: corner {corner!r} check {check!r} has {label} {got!r} in "
                            f"{path} but {want!r} in fit.json; the two disagree, so the published "
                            "verdict and its evidence did not come from the same analysis")
        return [f"{name}\t{row}" for row in rows]
    # No per-corner analysis list to match against: fall back to requiring the
    # corners to agree with each other and to carry the closure's own checks.
    full = max(checks.values(), key=len) if checks else set()
    for corner, present in sorted(checks.items()):
        if present != full:
            raise RecordError(
                f"{name}: corner {corner!r} in {path} has checks {sorted(present)} where other "
                f"corners have {sorted(full)}; the table is missing rows and the verdict would "
                "be published without them")
    required = {"setup", "hold", "minimum_pulse_width"}
    if checks and not required <= full:
        raise RecordError(
            f"{name}: {path} carries checks {sorted(full)}, missing "
            f"{sorted(required - full)}; the closure rests on those")
    return [f"{name}\t{row}" for row in rows]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--record", type=Path, required=True)
    parser.add_argument("--fit", action="append", required=True, metavar="NAME=DIR")
    args = parser.parse_args(argv)
    try:
        record = (REPO / args.record).resolve() if not args.record.is_absolute() else args.record
        record.mkdir(parents=True, exist_ok=True)
        fits = []
        seen: set[str] = set()
        rows = ["fit\tcorner\thold_only\tcheck\tcoverage\tpaths\tworst_slack_ns\tfrom\tto"]
        for item in args.fit:
            if "=" not in item:
                raise RecordError(f"--fit wants NAME=DIR, not {item!r}")
            name, _, directory = item.partition("=")
            # A repeated name would leave two indistinguishable rows in
            # quartus.json and timing.tsv while quartus-inputs.json, which is
            # keyed by name, silently kept only the last.
            if not name:
                raise RecordError(f"--fit needs a name before the '=': {item!r}")
            if name in seen:
                raise RecordError(f"--fit name {name!r} is given twice; each fit needs its own name")
            seen.add(name)
            output = Path(directory).resolve()
            entry = collect(name, output)
            fits.append(entry)
            rows.extend(timing_rows(name, output, json.loads((output / "fit.json").read_text())))
        # Each fit records the revision it was prepared from. The collector's
        # own HEAD is not that revision if the checkout moved in between, so it
        # is reported separately and a disagreement is named, never smoothed.
        collected_at = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=REPO, text=True).strip()
        def commit(fit):
            return revision_commit(fit.get("fes_revision"))
        # Only when EVERY fit supplies a commit: one fit with a revision beside
        # others with none would otherwise set the aggregate and read as
        # agreement, attributing the unversioned fits to that checkout.
        commits = [commit(fit) for fit in fits]
        revisions = sorted({value for value in commits if value})
        agreed = bool(revisions) and len(revisions) == 1 and all(commits)
        dirty = sorted(fit["fit"] for fit in fits if fit.get("source_clean") is False)
        unrecorded = sorted(fit["fit"] for fit in fits if not commit(fit))
        hosts = sorted({fit["host"] for fit in fits if fit["host"]})
        (record / "host.json").write_text(json.dumps({
            "fes_revision": revisions[0] if agreed else None,
            "fit_revisions": revisions,
            "collected_at_revision": collected_at,
            "fits_from_a_modified_checkout": dirty,
            "fits_with_no_recorded_revision": unrecorded,
            "revision_note": ("every fit was prepared from one revision"
                              if agreed else
                              "the fits were prepared from different revisions, or some predate "
                              "the revision being recorded; see each fit's own fes_revision")
                              + (". A commit alone does not describe a fit prepared from a modified "
                                 "checkout: those fits are named in fits_from_a_modified_checkout "
                                 "and each carries its own tracked diff" if dirty else ""),
            "hosts": hosts,
            "uname": platform.uname()._asdict(),
            "evidence_scope": "internal virtual-pin characterisation fits; no board I/O, no seal, "
                              "no programming artifact and no hardware acceptance",
            "comparison_note": "Cyclone V ALMs and Agilex 5 ALMs are different units, and M10K and "
                               "M20K are different blocks. Figures are reported per device with that "
                               "device's totals. No cross-device ratio is computed here.",
        }, indent=2, sort_keys=True) + "\n")
        (record / "quartus.json").write_text(json.dumps(
            {"fits": fits}, indent=2, sort_keys=True) + "\n")
        (record / "quartus-inputs.json").write_text(json.dumps(
            {fit["fit"]: {"netlist": fit["netlist"], "seed": fit["seed"],
                          "period_ns": fit["period_ns"], "quartus": fit["quartus"],
                          "device": fit["device"]} for fit in fits},
            indent=2, sort_keys=True) + "\n")
        (record / "timing.tsv").write_text("\n".join(rows) + "\n")
        print(f"record written: {record} ({len(fits)} fits)")
        return 0
    except (OSError, RecordError, subprocess.SubprocessError, ValueError) as error:
        print(str(error), file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
