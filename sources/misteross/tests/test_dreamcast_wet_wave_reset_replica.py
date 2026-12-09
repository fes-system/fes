"""License-free physical wave-reset replica witness tests."""

from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_wave_reset_replica as wet


def table(rows):
    return "".join("\t".join(map(str, row)) + "\n" for row in rows)


class WetWaveResetReplicaTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name)
        self.native = self.out / "native.tsv"
        self.paths = self.out / "paths.tsv"
        self.ids = {wet.STAGE: "40", wet.BASE: "41", wet.COPY: "42"}
        regs = wet.MEMBERS | wet.RELATED | {wet.FABRIC_RELEASE, wet.WAVE_RELEASE}
        self.sites = {reg: f"FF_X{i}_Y2_N3" for i, reg in enumerate(sorted(regs))}
        self.write_fixture()

    def write_fixture(self):
        rows = []
        cmp_profile, tq_profile = {}, {}
        for reg in sorted(wet.MEMBERS):
            a = self.ids[reg]
            rows += [("CMP", reg, a, "FF", self.sites[reg])]
            rows += [("CMPIN", reg, 0, "CLK", "", 0, 0, 0, 3, 51, wet.PLL, wet.PLL + "~O_OUT_CLK1"),
                     ("CMPIN", reg, 3, "CLRN", "", 0, 0, 1, 4, 0, wet.HARD_RESET, wet.HARD_RESET)]
            peers = {"clk": {wet.CLOCK_ROOT}, "clrn": {wet.FABRIC_RELEASE, wet.WAVE_RELEASE}}
            if reg == wet.STAGE:
                rows.append(("CMPIN", reg, 1, "D", "", 0, 1, 0, "", "", "", ""))
                cmp = [(0, self.ids[n], 1, n, "FF", "D") for n in (wet.BASE, wet.COPY)]
                tq = [(n, wet.HOLLY) for n in (wet.BASE, wet.COPY)]
            else:
                rows.append(("CMPIN", reg, 1, "D", "", 0, 0, 0, self.ids[wet.STAGE], 0, wet.STAGE, wet.STAGE))
                peers["d"] = {wet.STAGE}
                cmp = [(0, "50" if reg == wet.BASE else "51", 0, reg + "|fixture", "LCELL_COMB", "DATAA")]
                tq = [(reg + "|fixture", wet.HOLLY)]
                if reg == wet.COPY:
                    tq.extend((n, wet.REF) for n in sorted(wet.RELATED))
            cmp_profile[reg] = (len(cmp), wet.load_digest(x[3:] for x in cmp))
            tq_profile[reg] = (len(tq), wet.load_digest(tq))
            rows += [("QCNT", reg, 0, "Q", len(cmp)), *(("CMPQ", reg, *sink) for sink in cmp)]
            rows += [("TQ", reg, "tennm_ff"), ("CLOCK", reg, wet.HOLLY, "10.000")]
            rows += [("PIN", reg, reg + "|" + pin, pin) for pin in peers]
            rows += [("ROOT", reg, reg + "|" + pin, x) for pin, srcs in peers.items() for x in sorted(srcs)]
            rows += [("IN", reg, x) for x in sorted(set().union(*peers.values()))]
            rows += [("OUTCOUNT", reg, len(tq)), *(("OUT", reg, *x) for x in tq), ("ASYNC", reg, 0)]
        self.enterContext(patch.object(wet, "CMP_LOADS", cmp_profile))
        self.enterContext(patch.object(wet, "TQ_LOADS", tq_profile))
        self.native.write_text(table(rows))

        rows = [("corner", "kind", "source", "pin", "from_clock", "to_clock", "slack", "full_report")]
        for corner in sorted(wet.wet_reset.CORNERS):
            for (kind, source, pin), (fc, tc) in sorted(wet.ARCS.items()):
                dest = pin.rsplit("|", 1)[0]
                file = f"arc-{len(rows)-1:03d}.rpt"
                rows.append((corner, kind, source, pin, fc, tc, "0.200", file))
                fields = {
                    "From Node": source, "To Node": dest, "Launch Clock": fc, "Latch Clock": tc,
                    "Worst-Case Operating Conditions": corner, "Slack": "0.200",
                    "SDC Exception": "No SDC Exception on Path",
                }
                (self.out / file).write_text(
                    f"Report Timing: Found 1 {kind} paths (0 violated).\n"
                    f"Path #1: {kind.capitalize()} slack is 0.200\n"
                    + "".join(f"; {name} ; {value} ;\n" for name, value in fields.items())
                    + f"; Statistics\n; Data Arrival Path\n"
                    f"; a; b; c; d; e; {self.sites[source]}; ALM Register; {source}|q;\n"
                    f"; a; b; c; d; e; {self.sites[dest]}; ALM Register; {pin};\n; Data Required Path\n"
                )
        self.paths.write_text(table(rows))

    def edit_row(self, file, predicate, index, value):
        rows = [line.split("\t") for line in file.read_text().splitlines()]
        changed = [row for row in rows if predicate(row)]
        self.assertEqual(len(changed), 1)
        changed[0][index] = value
        file.write_text(table(rows))

    def test_exact_replica_and_four_corner_timing(self):
        proof = wet.inspect(self.out)
        self.assertEqual(proof["timed_arcs"], 56)
        self.assertEqual(proof["fabric_clear_slack_ns"], {
            f"{c}/{k}": "0.200" for c in wet.wet_reset.CORNERS for k in ("recovery", "removal")
        })
        self.assertEqual(proof["q_loads"][wet.COPY]["sdram"], 3)
        self.assertEqual(proof["clear_pins"], [[wet.FABRIC_RELEASE, wet.COPY + "|clrn"],
                                               [wet.WAVE_RELEASE, wet.COPY + "|clrn"]])

    def test_same_root_names_are_not_physical_driver_proof(self):
        self.edit_row(self.native, lambda r: r[:4] == ["CMPIN", wet.COPY, "3", "CLRN"], 8, "84")
        with self.assertRaisesRegex(ValueError, "common physical CLRN"):
            wet.inspect(self.out)

    def test_changed_clear_polarity_fails(self):
        self.edit_row(self.native, lambda r: r[:4] == ["CMPIN", wet.COPY, "3", "CLRN"], 7, "0")
        with self.assertRaisesRegex(ValueError, "physical CLRN"):
            wet.inspect(self.out)

    def test_copy_fed_by_base_q_is_not_stage_zero(self):
        self.edit_row(self.native, lambda r: r[:4] == ["CMPIN", wet.COPY, "1", "D"], 8, self.ids[wet.BASE])
        with self.assertRaisesRegex(ValueError, "literal first stage Q"):
            wet.inspect(self.out)

    def test_same_count_different_terminal_fails(self):
        self.edit_row(self.native, lambda r: r[:3] == ["OUT", wet.COPY, min(wet.RELATED)], 2, wet.W + "fake|wlive1")
        with self.assertRaisesRegex(ValueError, "terminal inventory"):
            wet.inspect(self.out)

    def test_repeated_timing_arc_fails(self):
        self.paths.write_text(self.paths.read_text() + self.paths.read_text().splitlines()[1] + "\n")
        with self.assertRaisesRegex(ValueError, "unrelated timing arc"):
            wet.inspect(self.out)

    def test_no_claim_when_recovery_evidence_absent(self):
        self.paths.write_text("".join(line + "\n" for line in self.paths.read_text().splitlines()
                                      if "\trecovery\t" not in line))
        with self.assertRaisesRegex(ValueError, "incomplete four-corner"):
            wet.inspect(self.out)

    def test_exception_on_required_path_fails(self):
        report = self.out / "arc-000.rpt"
        report.write_text(report.read_text().replace("No SDC Exception on Path", "set_false_path"))
        with self.assertRaisesRegex(ValueError, "unexpected exception"):
            wet.inspect(self.out)

    def test_full_path_must_match_cmp_site(self):
        report = next(x for x in self.out.glob("arc-*.rpt") if f"{wet.COPY}|clrn" in x.read_text())
        report.write_text(report.read_text().replace(self.sites[wet.COPY], "FF_X90_Y90_N90"))
        with self.assertRaisesRegex(ValueError, "physical FF site"):
            wet.inspect(self.out)

    def test_extra_or_linked_evidence_fails(self):
        (self.out / "alias").symlink_to(self.native)
        with self.assertRaisesRegex(ValueError, "unexpected report inventory"):
            wet.inspect(self.out)


if __name__ == "__main__":
    unittest.main()
