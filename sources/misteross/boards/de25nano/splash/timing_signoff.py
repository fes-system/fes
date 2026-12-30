"""Timing and design-check sign-off of a fitted DE25 boot splash.

The compile must meet every reported timing check, and its Design Assistant
report may hold only the four findings reviewed here, unwaived and exactly as
listed. Anything else stops the build before it writes a `.core.rbf`.

Reviewed findings:
- TMC-20012 and TMC-20011: the ports the Menu's sign-off accepts for the same
  HDMI set-up block and heartbeat LED (`scanout/vendor_reference.py`,
  `scanout/async_inputs.py`). The picture outputs are timed in `clocks.sdc`.
- RDC-50003: three reset synchronizers in the 100 MHz domain, the top one and
  Platform Designer's root and peripheral controllers behind it. They may let
  go in different cycles. No block here relies on them doing so together: the
  only f2sdram initiator is tied off, and the software-owned peripherals are
  not used until long after configuration.
- RES-50101: the peripheral controller synchronizes the top reset again in its
  own clock domain. That only adds cycles to the release.
"""
from decimal import Decimal, InvalidOperation
import hashlib
from pathlib import Path
import re

from boards.de25nano.scanout import async_inputs, vendor_reference

POLICY = "de25-splash-timing-signoff-v1"
SUMMARY = "golden_top.sta.summary"
DESIGN_CHECK = "golden_top.tq.drc.signoff.rpt"
RULES = 85

SYSTEM = "pll_inst|iopll_0_outclk0"
PIXEL = "fes_video_inst|video_clock|iopll_0_outclk0"
REFERENCE = "fes_video_inst|video_clock|iopll_0_refclk"
OUTPUT = "HDMI_TX_CLK"
REQUIRED = {(kind, clock) for clock in (SYSTEM, PIXEL, REFERENCE)
            for kind in ("Setup", "Hold", "Recovery", "Removal")} | {("Setup", OUTPUT), ("Hold", OUTPUT)}

TOP_RESET = "fes_top_reset_inst|sync_regs"
ROOT_HEAD = "soc_inst|rst_controller|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]"
PERIPHERAL_HEAD = ("soc_inst|subsys_periph|rst_controller|alt_rst_sync_uq1|"
                   "altera_reset_synchronizer_int_chain[1]")
RESET_HEADS = {TOP_RESET + "[0]", ROOT_HEAD, PERIPHERAL_HEAD}
RESET_SOURCES = {
    "pll_inst|iopll_0|tennm_ph2_iopll~pll_ctrl_reg",
    "auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|"
    "sdm_gpo_out_user_reset~internal_ctrl_clock.reg",
    TOP_RESET + "[1]",
}
FINDINGS = {"TMC-20012": 3, "TMC-20011": 2, "RDC-50003": 1, "RES-50101": 1}


def require(condition, message):
    if not condition:
        raise ValueError("splash timing sign-off: " + message)


def timing(text):
    """Every check in the timing summary, all of them met."""
    blocks = re.findall(r"^Type\s*:\s*(Setup|Hold|Recovery|Removal|Minimum Pulse Width) '([^'\n]+)'\n"
                        r"Slack\s*:\s*(\S+)[ \t]*\nTNS\s*:\s*(\S+)[ \t]*\nCorner:\s*([^\n]+)", text, re.M)
    require(blocks and len(blocks) == len(re.findall(r"^Type\s*:", text, re.M)), "unknown timing check")
    names = {(kind, clock) for kind, clock, *_ in blocks}
    require(len(names) == len(blocks), "duplicate timing check")
    require(REQUIRED <= names and {("Minimum Pulse Width", c) for c in (SYSTEM, PIXEL)} <= names,
            "missing timing check")
    for kind, clock, slack, tns, _ in blocks:
        try:
            values = Decimal(slack), Decimal(tns)
        except InvalidOperation:
            values = (Decimal("NaN"),)
        require(all(v.is_finite() for v in values), f"invalid timing number: {kind} {clock}")
        require(values[0] >= 0 and values[1] == 0, f"timing not met: {kind} {clock} {slack} ns")
    return [{"type": kind, "clock": clock, "slack_ns": slack, "tns_ns": tns, "corner": corner.strip()}
            for kind, clock, slack, tns, corner in blocks]


def detail(report, rule, header):
    """The data rows of one failed rule's own section."""
    sections = [s for s in re.split(r"(?m)^Status:\s*", report)[1:]
                if re.search(rf"^; {rule} - [^;]+;", s, re.M)]
    require(len(sections) == 1 and sections[0].startswith("FAIL"), "missing/ambiguous detail of " + rule)
    table = async_inputs.rows(sections[0])
    require(len(table) > 2 and len(table[0]) == 1 and table[1] == header
            and all(len(row) == len(header) for row in table[2:]), "changed table of " + rule)
    return table[2:]


def design_check(report):
    """Exactly the four reviewed findings, none waived."""
    declared = set(re.findall(r"Design Assistant \(Signoff\) Results - (\d+) of (\d+) Rules Failed", report))
    require(declared == {(str(len(FINDINGS)), str(RULES))}, "changed design-check result")
    rules = re.findall(r"^; ([A-Z]+-\d+) - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;\s*([\d,]+)\s*;\s*([\d,]+)\s*;",
                       report, re.M)
    require(len(rules) == RULES and len({rule for rule, *_ in rules}) == RULES, "incomplete design-check rules")
    counts = {rule: int(count.replace(",", "")) for rule, count, _ in rules}
    require({rule: count for rule, count in counts.items() if count} == FINDINGS
            and all(waived == "0" for *_, waived in rules), "unreviewed or waived design-check finding")

    outputs = vendor_reference.output_findings(report, timed_video=True)
    inputs = async_inputs.input_findings(report)
    clock, chains, heads, sources, waived = detail(report, "RDC-50003", [
        "Reset Clock Domain", "Number of Reset Chains", "Reset Chain Register Heads", "Reset Sources", "Waived"])[0]
    require((clock, chains, waived) == (SYSTEM, "3", "") and sorted(heads.split()) == sorted(RESET_HEADS)
            and sorted(sources.split()) == sorted(RESET_SOURCES), "changed reset synchronizers")
    require(detail(report, "RES-50101", ["From", "To", "From/To Clock", "Waived"])
            == [[TOP_RESET + "[1]", PERIPHERAL_HEAD, SYSTEM, ""]], "changed same-clock reset path")
    return [{"id": "TMC-20012", "ports": outputs}, {"id": "TMC-20011", "ports": inputs},
            {"id": "RDC-50003", "clock": SYSTEM, "heads": sorted(RESET_HEADS), "sources": sorted(RESET_SOURCES)},
            {"id": "RES-50101", "from": TOP_RESET + "[1]", "to": PERIPHERAL_HEAD}]


def verify(reports):
    reports = Path(reports)
    data = {}
    for name in (SUMMARY, DESIGN_CHECK):
        path = reports / name
        require(path.is_file() and not path.is_symlink(), "missing report: " + name)
        data[name] = path.read_bytes()
    return {"policy": POLICY, "timing_checks": timing(data[SUMMARY].decode()),
            "reviewed_findings": design_check(data[DESIGN_CHECK].decode()),
            "reports_sha256": {name: hashlib.sha256(value).hexdigest() for name, value in data.items()}}
