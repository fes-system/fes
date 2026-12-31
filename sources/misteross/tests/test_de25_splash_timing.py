"""The DE25 boot splash is accepted only with met timing and the four reviewed findings."""
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.splash import build, timing_signoff as S

DELAY = "No {0} delay was set on the {0} port."
# The splash's fitted reports, from the build of 907c4804.
SLACKS = [
    ("Setup", S.OUTPUT, "0.901"), ("Setup", S.SYSTEM, "5.531"), ("Setup", S.PIXEL, "8.879"),
    ("Setup", S.REFERENCE, "17.968"), ("Hold", S.SYSTEM, "0.002"), ("Hold", S.REFERENCE, "0.097"),
    ("Hold", S.PIXEL, "0.132"), ("Hold", S.OUTPUT, "6.136"), ("Recovery", S.SYSTEM, "7.032"),
    ("Recovery", S.PIXEL, "12.560"), ("Recovery", S.REFERENCE, "18.473"), ("Removal", S.SYSTEM, "0.172"),
    ("Removal", S.PIXEL, "0.181"), ("Removal", S.REFERENCE, "0.259"),
    ("Minimum Pulse Width", S.SYSTEM, "0.220"), ("Minimum Pulse Width", S.PIXEL, "6.000"),
]
TABLES = {
    "TMC-20012": ("High", [["Port", "Reason", "Waived"]] + [
        [port, DELAY.format("output"), ""] for port in ("LED[7]", "HDMI_I2C_SCL", "HDMI_I2C_SDA")]),
    "TMC-20011": ("High", [["Port", "Reason", "Waived"]] + [
        [port, DELAY.format("input"), ""] for port in ("HDMI_I2C_SDA", "HDMI_TX_INT")]),
    "RDC-50003": ("Medium", [
        ["Reset Clock Domain", "Number of Reset Chains", "Reset Chain Register Heads", "Reset Sources", "Waived"],
        [S.SYSTEM, "3", "   ".join(sorted(S.RESET_HEADS)), "   ".join(sorted(S.RESET_SOURCES)), ""]]),
    "RES-50101": ("Low", [["From", "To", "From/To Clock", "Waived"],
                          ["fes_top_reset_inst|sync_regs[1]", S.PERIPHERAL_HEAD, S.SYSTEM, ""]]),
}


def summary(slacks=SLACKS):
    return "".join(f"Type  : {kind} '{clock}'\nSlack : {slack}\nTNS   : 0.000\nCorner: Slow fix4 0C Model\n\n"
                   for kind, clock, slack in slacks)


def report():
    rules = {name: (severity, len(rows) - 1) for name, (severity, rows) in TABLES.items()}
    rules.update({f"CDC-{50001 + n}": ("High", 0) for n in range(S.RULES - len(rules))})
    text = f"; Design Assistant (Signoff) Results - {len(TABLES)} of {S.RULES} Rules Failed ;\n"
    text += "".join(f"; {name} - Title ; {severity} ; {count} ; 0 ; sdc, system ;\n"
                    for name, (severity, count) in rules.items())
    for name, (severity, count) in rules.items():
        rows = TABLES[name][1] if count else []
        text += (f"\nStatus:\t\t{'FAIL' if count else 'PASS'}\nSeverity:\t\t{severity}\n"
                 f"Number of violations: \t{count}\n; {name} - Title ;\n")
        text += "".join("; " + " ; ".join(row) + " ;\n" for row in rows)
    return text


class SplashTimingTests(unittest.TestCase):
    def directory(self, timing=None, checks=None):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        reports = root / "project/output_files"
        reports.mkdir(parents=True)
        (reports / S.SUMMARY).write_text(summary() if timing is None else timing)
        (reports / S.DESIGN_CHECK).write_text(report() if checks is None else checks)
        (root / "build.json").write_text(json.dumps({"timing_acceptance": "not-qualified", "board": "de25_nano"}))
        return root

    def test_the_reviewed_fit_is_accepted_and_recorded(self):
        root = self.directory()
        build.accept_timing(root)
        review = json.loads((root / "timing-signoff.json").read_text())
        self.assertEqual({f["id"] for f in review["reviewed_findings"]}, set(S.FINDINGS))
        self.assertEqual(review["reviewed_findings"][0]["ports"], ["HDMI_I2C_SCL", "HDMI_I2C_SDA", "LED[7]"])
        self.assertEqual(len(review["timing_checks"]), len(SLACKS))
        self.assertEqual(json.loads((root / "build.json").read_text()),
                         {"timing_acceptance": S.POLICY, "board": "de25_nano"})

    def test_missed_missing_or_unknown_timing_is_refused(self):
        good = summary()
        block = summary([("Hold", S.SYSTEM, "0.002")])
        for bad in (good.replace("Slack : 0.002", "Slack : -0.001"),
                    good.replace("TNS   : 0.000", "TNS   : -0.010", 1),
                    good.replace("Slack : 0.002", "Slack : NaN"),
                    good.replace("Slack : 0.002", "Slack : --"),
                    good.replace(block, ""), good + block,
                    good + "Type  : Net Delay 'set_net_delay'\nSlack : 1.0\n", ""):
            with self.subTest(bad=bad[-80:]), self.assertRaises(ValueError):
                S.timing(bad)

    def test_any_other_finding_is_refused_and_nothing_is_recorded(self):
        good = report()
        changes = (
            ("; CDC-50001 - Title ; High ; 0 ; 0 ;", "; CDC-50001 - Title ; High ; 1 ; 0 ;"),
            ("; RES-50101 - Title ; Low ; 1 ; 0 ;", "; RES-50101 - Title ; Low ; 1 ; 1 ;"),
            ("; TMC-20012 - Title ; High ; 3 ; 0 ;", "; TMC-20012 - Title ; High ; 4 ; 0 ;"),
            ("; LED[7] ;", "; HDMI_TX_DE ;"),
            ("; HDMI_TX_INT ;", "; CLOCK0_50 ;"),
            ("; 3 ; " + "   ".join(sorted(S.RESET_HEADS)), "; 2 ; " + "   ".join(sorted(S.RESET_HEADS))),
            (S.ROOT_HEAD, "soc_inst|other|head"),
            (S.TOP_RESET + "[1] ; " + S.PERIPHERAL_HEAD, S.TOP_RESET + "[1] ; " + S.ROOT_HEAD),
            ("; CDC-50002 - Title ; High ; 0 ; 0 ; sdc, system ;\n", ""),
            ("4 of 85 Rules Failed", "5 of 85 Rules Failed"),
        )
        for before, after in changes:
            with self.subTest(after=after):
                self.assertEqual(good.count(before), 1)
                root = self.directory(checks=good.replace(before, after))
                with self.assertRaises(ValueError):
                    build.accept_timing(root)
                self.assertFalse((root / "timing-signoff.json").exists())
                self.assertIn("not-qualified", (root / "build.json").read_text())

    def test_missing_report_is_refused(self):
        root = self.directory()
        (root / "project/output_files" / S.DESIGN_CHECK).unlink()
        with self.assertRaises(ValueError):
            build.accept_timing(root)


if __name__ == "__main__":
    unittest.main()
