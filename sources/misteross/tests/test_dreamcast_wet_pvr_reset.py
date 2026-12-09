"""Asset-free exact advisory-to-physical-proof join tests."""
import hashlib
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_pvr_reset as p


def drc(node, count, site="(64, 22)"):
    row = [node, site, str(count), "(58, 22)", "23", "236468", ""]
    table = "".join("; " + " ; ".join(r) + " ;\n" for r in (p.TMC_COLUMNS, row))
    return "; TMC-20602 - Endpoint Tension ; Low ; 1 ; 0 ;\nStatus: FAIL\n; TMC-20602 - Endpoint Tension ;\n" + table


def fixture(nodes, role, count=1):
    _, atom, roots = p.profile([role] if isinstance(role, str) else role)
    rows = [("inventory", *nodes), ("clock", p.BUS, "10.000", "0.000 5.000")]
    loads = {}
    for n in nodes:
        target = n.replace("pvr_display|soft_reset[1]", "renderer.frame|raster_done")
        targets = {target} | {target + f"[{bit}]" for bit in range(count - 1)}
        loads[n] = (count, hashlib.sha256(("\n".join(sorted(targets)) + "\n").encode()).hexdigest())
        rows.extend([("cell", n, atom), ("async", n, "408", "0")])
        rows.extend(("to", n, peer) for peer in sorted(targets))
        for pin, sources in roots.items():
            rows.extend(("root", n, pin, peer) for peer in sorted(sources))
        rows.extend(("from", n, peer) for peer in sorted(set().union(*roots.values())))
    for c in sorted(p.CORNERS):
        for n in nodes:
            target = n.replace("pvr_display|soft_reset[1]", "renderer.frame|raster_done")
            for k in ("setup", "hold"):
                for r, s, t in (("from", n, target), ("to", p.DATA, n), ("data", p.DATA, n)):
                    end = f"{t}|d" if r == "data" else t
                    points = f"{s};{s}|q;{t}|d" + ("" if r == "data" else f";{t}")
                    rows.append(("path", c, r, n, k, s, end, p.BUS, p.BUS, "0.234", points))
    return "".join("\t".join(r) + "\n" for r in rows), loads


class WetPvrNative(unittest.TestCase):
    def test_exact_profiles_and_native_counts(self):
        for node, count in ((p.BASE, 10183), (p.REPLICA, 9955)):
            self.assertEqual(p.advisory(drc(node, count))[0], node)
            with self.assertRaisesRegex(ValueError, "endpoint count"):
                p.advisory(drc(node, count+1))
        with self.assertRaisesRegex(ValueError, "advisory name"):
            p.advisory(drc(p.BASE+"~DUPLICATE_1", 10183))

    def test_exact_a620_site_and_complete_proof(self):
        row = p.advisory(drc(p.BASE, 10033, "(68, 22)"))
        with self.assertRaisesRegex(ValueError, "endpoint count"):
            p.advisory(drc(p.BASE, 10033, "(68, 23)"))
        with self.assertRaisesRegex(ValueError, "endpoint count"):
            p.advisory(drc(p.BASE, 10034, "(68, 22)"))
        proof, loads = fixture((p.BASE,), row, count=10033)
        with TemporaryDirectory() as work, patch.object(p, "A620_BASE_LOADS", loads):
            report = Path(work)/"proof.tsv"
            report.write_text(proof)
            verified = p.inspect(report, row)
            self.assertEqual(verified["timing_rows"], 24)
            self.assertEqual(verified["loads"], {p.BASE: 10033})
            for old, new, error in (
                ("\tena\t" + p.P + "write_pending\n", "\tena\t" + p.P + "write_pending~DUPLICATE\n", "roots"),
                ("\t0.234\t", "\t0.000\t", "nonpositive"),
                ("\t" + p.G + "console|machine|renderer.frame|raster_done[0]\n",
                 "\t" + p.G + "console|machine|renderer.frame|other_local\n", "load inventory"),
            ):
                self.assertIn(old, proof)
                report.write_text(proof.replace(old, new, 1))
                with self.subTest(error=error), self.assertRaisesRegex(ValueError, error):
                    p.inspect(report, row)

    def test_exact_advisory_join_and_mutants(self):
        with TemporaryDirectory() as work:
            f = Path(work)/"proof.tsv"
            original_text, original_loads = fixture((p.BASE,), p.BASE)
            replica_text, replica_loads = fixture((p.BASE, p.REPLICA), p.REPLICA)
            with patch.object(p, "ORIGINAL_LOADS", original_loads), patch.object(p, "REPLICA_LOADS", replica_loads):
                original = p.advisory(drc(p.BASE, 1))
                copy = p.advisory(drc(p.REPLICA, 1))
                f.write_text(original_text)
                self.assertEqual(p.inspect(f, original)["timing_rows"], 24)
                with self.assertRaisesRegex(ValueError, "expected fitted reset inventory"):
                    p.inspect(f, copy)
                f.write_text(replica_text)
                self.assertEqual(p.inspect(f, copy)["timing_rows"], 48)
                f.write_text(original_text)
                with self.assertRaisesRegex(ValueError, "census disagrees"):
                    p.inspect(f, [*original[:2], "2", *original[3:]])
                for old,new in (("\t408\t0", "\t408\t1"), ("\t408\t0", "\t0\t0"),
                                ("\td\t"+p.DATA, "\tena\t"+p.DATA),
                                ("\tena\t"+p.P+"write_pending~DUPLICATE", "\td\t"+p.P+"write_pending~DUPLICATE"),
                                (";"+p.BASE+"|d\n", ";"+p.BASE+"|ena\n"),
                                ("\ttennm_ff\n", "\ttennm_ff_hipi\n"),
                                ("10.000", "5.000"), ("0.234", "-0.234"),
                                ("\t"+p.BUS+"\t"+p.BUS+"\t", "\t"+p.BUS+"\tforeign\t"),
                                ("\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|raster_done",
                                 "\t"+p.BASE+"\tsoc_inst|external"),
                                ("\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|raster_done",
                                 "\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|other_local")):
                    self.assertIn(old, original_text)
                    f.write_text(original_text.replace(old,new,1))
                    with self.subTest(old=old), self.assertRaises(ValueError):
                        p.inspect(f, original)
                f.write_text("".join(original_text.splitlines(keepends=True)[:-1]))
                with self.assertRaisesRegex(ValueError, "missing corner"):
                    p.inspect(f, original)
