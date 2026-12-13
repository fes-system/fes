"""License-free reset sidecar tests with synthetic native-format reports."""

import csv
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_reset as wet
from boards.de25nano.dreamcast import wet_routes_signoff as routes


def table(out, file, fields, rows):
    with (out / file).open("w", newline="") as stream:
        writer = csv.writer(stream, delimiter="\t")
        if fields is not None:
            writer.writerow(fields)
        writer.writerows(rows)


def write_reports(out):
    out.mkdir()
    audio = wet.A + "|"
    wave = wet.W + "|"
    root = wet.V
    register_stage = [(audio + "lock_source[0]", audio + "lock_source[1]", wet.H),
                      (audio + "lock_meta", audio + "lock_sync", wet.M),
                      (root + "[0]", root + "[1]", wet.R)]
    release = [(root + "[1]", wave + f"{domain}_rst[{index}]", wet.R, clock)
               for domain, clock in (("fab", wet.H), ("sd", wet.R)) for index in range(2)]
    release += [(audio + "lock_sync", audio + name, wet.M, wet.M)
                for name in ("pin_i2s", "pin_lrclk")]
    topo = [("direct_D", src, dst + "|d", clk) for src, dst, clk in register_stage]
    topo += [("downstream_clear", src, dst + "|clrn", clock) for src, dst, _, clock in release]
    topo += [("audio_pll", wet.LOCK, pin, pin.rsplit("|", 1)[0]) for pin in sorted(wet.AUDIO_CUTS)]
    topo += [("wave_clear", wet.MPLL + "|lock", pin, wet.SDM + " " + wet.MPLL + "|lock")
             for pin in sorted(wet.WAVE_CUTS)]
    fanout = {wet.WR: {prefix + "fixture" for prefix in wet.WAVE_SECTIONS},
              audio + "lock_source[1]": {audio + f"held_sample[{b}]" for b in range(32)},
              audio + "lock_sync": set()}
    for src, dst, _, _ in release:
        fanout[src].add(dst)
    topo += [("release_fanout", src, dst, "") for src, group in fanout.items() for dst in sorted(group)]
    table(out, "topology.tsv", ("role", "from", "to", "detail"), topo)
    table(out, "clocks.tsv", None, [
        (wet.H, "10.000", "0.000 5.000", wet.MPLL + "|ref_clk0"),
        (wet.R, "20.000", "0.000 10.000", ""),
        (wet.M, "81.379", "0.000 40.689 ", wet.AUDIO_PLL + "|ref_clk0")])
    cuts = [(wet.LOCK, pin) for pin in sorted(wet.AUDIO_CUTS)]
    cuts += [("", pin) for pin in sorted(wet.WAVE_CUTS)]
    corners = sorted(wet.CORNERS)
    table(out, "assertion-cuts.tsv", ("corner", "kind", "through", "pin", "timed_count"),
          [(corner, kind, src, pin, "0") for corner in corners for kind in ("recovery", "removal")
           for src, pin in cuts])

    def selector(name):
        return f"[get_pins -nocase -compatibility_mode {{{name}}}]"

    def exception(src, dst, line):
        return "; " + " ; ".join(["Complete", "set_false_path", "", "", "", selector(src) if src else "",
                                   "-to", selector(dst), "", "", "", "", "", line]) + " ;\n"

    (out / "exceptions.rpt").write_text(
        "".join(exception(wet.LOCK, p, "dreamcast/aica-audio-cdc.sdc:75") for p in sorted(wet.AUDIO_CUTS)) +
        exception("", root + "*|clrn", "dreamcast/aica-sdram.sdc:32"))
    (out / "ignored.rpt").write_text("No ignored SDC commands\n")
    release_in = {root + "[0]", wet.MPLL + "~pll_ctrl_reg", wet.SDM, "CLOCK0_50"}
    fab_in = {wave + "fab_rst[0]", wet.MPLL + "~c1cntr_reg", wet.G + "fabric_reset|sync_regs[1]", wet.WR}
    cones = {wet.P: (wet.PEND_INPUTS, {wave + "fixture"}), wet.PD: (wet.PEND_INPUTS, {wet.P, wet.PD}),
             wet.WR: (release_in, fanout[wet.WR]), wet.F: (fab_in, {wave + "fixture"})}
    aliases = [(wet.P if reg == wet.PD else reg, reg, direction, peer) for reg, (inputs, outputs) in cones.items()
               for direction, group in (("in", inputs), ("out", outputs)) for peer in sorted(group)]
    table(out, "endpoint-aliases.tsv", ("role", "register", "direction", "terminal"), aliases)
    tension = []
    for corner in corners:
        for reg, (inputs, outputs) in cones.items():
            src, dst = min(inputs), min(outputs)
            if reg == wet.PD:
                dst = wet.P
            anchor = wet.R if reg == wet.WR else wet.H
            for kind in ("setup", "hold"):
                tension += [(corner, reg, "-to", kind, src, reg + "|d", wet.H, anchor, "0.070"),
                            (corner, reg, "-from", kind, reg, dst, anchor, wet.H, "0.070")]
    table(out, "endpoint-tension.tsv", ("corner", "role", "direction", "kind", "source", "sink",
                                      "from_clock", "to_clock", "slack"), tension)

    pairs = [(kind, src, dst + "|d", clk, clk) for src, dst, clk in register_stage for kind in ("setup", "hold")]
    pairs += [(kind, src, dst + "|clrn", fc, tc)
              for src, dst, fc, tc in release for kind in ("recovery", "removal")]
    registers = sorted({n for _, src, dst, _, _ in pairs for n in (src, dst.rsplit("|", 1)[0])})
    locations = {name: f"FF_X{index}_Y1_N0" for index, name in enumerate(registers)}
    paths = []
    for corner in corners:
        for kind, src, pin, fc, tc in pairs:
            dst = pin.rsplit("|", 1)[0]
            filename = f"arc-{len(paths):03}.rpt"
            falling = src == audio + "lock_sync"
            headline = (f"Report Timing: Found 1 {kind} paths (0 violated).\n"
                        f"Path #1: {kind.capitalize()} slack is 1.100\n")
            fields = {
                "From Node": src, "To Node": dst, "Launch Clock": fc, "Latch Clock": tc + (" (INVERTED)" if falling else ""),
                "Worst-Case Operating Conditions": corner, "Slack": "1.100",
                "SDC Exception": "No SDC Exception on Path",
            }
            summary = "".join(f"; {name} ; {value} ;\n" for name, value in fields.items())
            detail = "; Statistics\n; Data Arrival Path\n"
            if falling:
                detail += "; 0.000 ; test ; launch edge time ;\n; 40.689 ; test ; latch edge time ;\n"
            detail += f"; a; b; c; d; e; {locations[src]}; ALM Register; {src}|q;\n"
            detail += f"; a; b; c; d; e; {locations[dst]}; ALM Register; {pin};\n; Data Required Path\n"
            (out / filename).write_text(headline + summary + detail)
            paths.append((corner, kind, src, pin, fc, tc, "1.100", filename))
    table(out, "paths.tsv", ("corner", "kind", "source", "pin", "from_clock", "to_clock", "slack", "full_report"), paths)


class DreamcastWetResetTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.original = self.root / "original/managed"
        self.copy = self.root / "private/managed"
        for root in (self.original, self.copy):
            (root / wet.PROJECT).mkdir(parents=True)
            (root.parent / "build-inputs.json").write_text(json.dumps({"parameters": {wet.PROFILE_KEY: wet.PROFILE}}))
            (root / "fit.bin").write_bytes(b"synthetic fitted identity")
        self.output = self.root / "output"
        self.tool = self.root / "sta"
        self.tool.write_bytes(b"mock executable")
        self.args = (self.original, self.copy, self.output, self.tool, lambda root: {"fit": wet.digest(root / "fit.bin")})

    def collect(self):
        def fake_run(argv, *, stdout, **kwargs):
            self.assertIn(str(self.copy / wet.PROJECT), argv)
            self.assertEqual(kwargs["timeout"], 600)
            stdout.write(b"synthetic stdout")
            write_reports(Path(argv[-1]))

        with patch.object(wet.subprocess, "run", side_effect=fake_run) as called:
            wet.collect(*self.args)
            called.assert_called_once()

    def test_exact_fitted_roles_bound_to_copy(self):
        self.collect()
        proof = wet.verify(*self.args)
        self.assertEqual(proof["timed_arcs"], 72)
        self.assertEqual(proof["physical_pairs"], 9)
        self.assertEqual(proof["endpoint_tension_paths"], 64)
        self.assertEqual(proof["raw_assertion_paths_cut"], 48)
        self.assertEqual(proof["effective_assertion_exceptions"], 5)
        self.assertEqual(len(json.loads((self.output / "receipt.json").read_text())["reports_sha256"]), 80)

    def test_dry_profile_or_other_fit_cannot_collect(self):
        self.copy.joinpath("fit.bin").write_bytes(b"different fit")
        with self.assertRaisesRegex(ValueError, "copy differs from fitted bindings"):
            wet.collect(*self.args)
        (self.original.parent / "build-inputs.json").write_text('{"parameters":{}}')
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            wet.collect(*self.args)
        self.assertFalse(self.output.exists())

    def test_report_semantics_reject_even_rehashed_mutations(self):
        self.collect()
        reports = self.output / "reports"
        cases = (
            ("topology.tsv", "lock_source[1]|d", "lock_source[2]|d", "single D receiver"),
            ("topology.tsv", "pin_i2s|clrn", "pin_i2s|aclr", "pins disagree"),
            ("clocks.tsv", "0.000 40.689 ", "0.000 39.689 ", "clock lineage"),
            ("endpoint-aliases.tsv", "controller_sync[1]", "controller_sync[1]~DUPLICATE", "registered control roles"),
            ("exceptions.rpt", "aica-sdram.sdc:32", "aica-sdram.sdc:33", "unexpected or duplicate raw assertion"),
            ("endpoint-tension.tsv", "0.070", "-0.070", "negative slack"),
            ("arc-000.rpt", "No SDC Exception on Path", "False Path", "unexpected exception"),
            ("arc-014.rpt", "40.689", "18.689", "physical latch edge time"),
        )
        for name, before, after, reject in cases:
            with self.subTest(name=name):
                artifact = reports / name
                original = artifact.read_text()
                self.assertIn(before, original)
                artifact.write_text(original.replace(before, after, 1))
                try:
                    with self.assertRaisesRegex(ValueError, reject):
                        wet.inspect(reports)
                finally:
                    artifact.write_text(original)

    def test_exact_c2cc_pending_source_replicas_require_physical_pin_proof(self):
        reports = self.root / "c2cc-reports"
        write_reports(reports)
        copy = "~DUPLICATE"
        bridge_idle = wet.W + "|bridge|host_state.IDLE"
        reply = wet.W + "|bridge|reply_sync[1]"
        group_active = wet.W + "|group|active"
        outstanding = wet.W + "|look|outstanding[3]"
        occupancy = wet.W + "|storeq|occupancy[3]"
        replacements = {
            bridge_idle: bridge_idle + copy,
            reply + copy: reply,
            group_active + copy: group_active,
            outstanding: outstanding + copy,
            occupancy: occupancy + copy,
        }
        self.assertEqual(len(wet.PEND_INPUTS_REPLICA_LAYOUT), 21)
        self.assertEqual(wet.PEND_INPUTS_REPLICA_LAYOUT,
                         (wet.PEND_INPUTS - replacements.keys()) | set(replacements.values()))
        self.assertEqual(wet.PEND_NEW_SOURCES, {bridge_idle, outstanding, occupancy})

        alias_file = reports / "endpoint-aliases.tsv"
        with alias_file.open(newline="") as stream:
            legacy = list(csv.reader(stream, delimiter="\t"))
        header, *aliases = legacy
        for row in aliases:
            if row[1] in (wet.P, wet.PD) and row[2] == "in":
                row[3] = replacements.get(row[3], row[3])
        for node in (wet.P, wet.PD):
            self.assertEqual({row[3] for row in aliases if row[1:3] == [node, "in"]},
                             wet.PEND_INPUTS_REPLICA_LAYOUT)
        table(reports, alias_file.name, header, aliases)
        with self.assertRaises(ValueError):
            wet.inspect(reports)  # Exact TimeQuest names without physical debug data are insufficient.

        cmp_rows = []
        for i, original in enumerate(sorted(wet.PEND_NEW_SOURCES)):
            for j, name in enumerate((original, original + copy)):
                n = 2 * i + j
                cmp_rows.extend((
                    ["REG", original, name, str(n), "FF", f"FF_X1_Y2_N{n}"],
                    ["IN", original, name, "0", "CLK", "", "0", "0", "0", "500", "51",
                     routes.HOLLY_PLL, routes.HOLLY_PLL + "~O_OUT_CLK1"],
                    ["IN", original, name, "1", "D", "", "0", "0", "0", str(230 + i), "0",
                     original + "~comb", original + "~comb"],
                    ["IN", original, name, "2", "ENA", "", "0", "0", "0", str(310 + i), "0",
                     original + "~enable", original + "~enable"],
                ))

        proof_table = wet.PENDING_SOURCE_REPORT
        table(reports, proof_table, None, cmp_rows)
        proof = wet.inspect(reports)
        self.assertEqual(proof["pending_source_replicas"], sorted(n + copy for n in wet.PEND_NEW_SOURCES))
        self.assertEqual((proof["timed_arcs"], proof["endpoint_tension_paths"]), (72, 64))

        bridge_copy = bridge_idle + copy
        for node in (wet.P, wet.PD):
            accepted = [wet.P, node, "in", bridge_copy]
            self.assertIn(accepted, aliases)
            for name, substitute in (
                ("one-sided old selection", [[wet.P, node, "in", bridge_idle]]),
                ("unknown fitted suffix", [[wet.P, node, "in", bridge_copy + "_1"]]),
                ("missing source", []),
                ("original and replica", [accepted, [wet.P, node, "in", bridge_idle]]),
            ):
                changed = [new for row in aliases for new in (substitute if row == accepted else [row])]
                table(reports, alias_file.name, header, changed)
                with self.subTest(pending_node=node, mutation=name), self.assertRaises(ValueError):
                    wet.inspect(reports)
        table(reports, alias_file.name, header, aliases)

        for pin, index, changed in (("CLK", 9, "501"), ("D", 9, "99"), ("ENA", 8, "1")):
            modified = [r[:] for r in cmp_rows]
            row, = [r for r in modified if r[0] == "IN" and r[2] == bridge_copy and r[4] == pin]
            row[index] = changed
            table(reports, proof_table, None, modified)
            with self.subTest(physical_pin=pin), self.assertRaisesRegex(ValueError, "different physical inputs"):
                wet.inspect(reports)
        without_clone = [r for r in cmp_rows if r[2] != bridge_copy]
        table(reports, proof_table, None, without_clone)
        with self.assertRaises(ValueError):
            wet.inspect(reports)

        # Only the exact new cone can carry this additional report.
        legacy_reports = self.root / "legacy-reports"
        write_reports(legacy_reports)
        self.assertNotIn("pending_source_replicas", wet.inspect(legacy_reports))
        table(legacy_reports, proof_table, None, cmp_rows)
        with self.assertRaises(ValueError):
            wet.inspect(legacy_reports)

    def test_receipt_rejects_artifact_tool_log_and_command_changes(self):
        self.collect()
        for artifact in (self.tool, self.output / "native.log", self.output / "reports/arc-000.rpt"):
            with self.subTest(artifact=artifact):
                original = artifact.read_bytes()
                artifact.write_bytes(original + b"\n")
                with self.assertRaisesRegex(ValueError, "receipt differs"):
                    wet.verify(*self.args)
                artifact.write_bytes(original)
        receipt_path = self.output / "receipt.json"
        receipt = json.loads(receipt_path.read_text())
        receipt["command"][-2] = str(self.original / wet.PROJECT)
        receipt_path.write_text(json.dumps(receipt))
        with self.assertRaisesRegex(ValueError, "receipt differs"):
            wet.verify(*self.args)

    def test_report_symlink_and_added_report_are_rejected(self):
        self.collect()
        reports = self.output / "reports"
        artifact = reports / "ignored.rpt"
        extra = reports / "extra.rpt"
        artifact.rename(extra)
        artifact.symlink_to(extra)
        with self.assertRaisesRegex(ValueError, "evidence inventory"):
            wet.inspect(reports)
        extra.rename(self.root / "ignored.rpt")
        with self.assertRaisesRegex(ValueError, "missing/linked"):
            wet.inspect(reports)


if __name__ == "__main__":
    unittest.main()
