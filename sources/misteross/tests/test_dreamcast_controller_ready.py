"""Fail-closed mutations for the fitted controller-ready witness."""
import copy
import hashlib
from itertools import product
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast.signoff import (
    ControllerFunctionalProof as f, ControllerPhysicalProof as c, controller_eda_binding,
    ControllerReplicaPhysicalProof as replica, CityControllerPhysicalProof as city,
    DiscClearProof as clear, CombinedClearProof as combined_clear,
    RoadControllerPhysicalProof as road, DiscControllerPhysicalProof as disc, controller_selection, wet_routes_signoff as routes,
)
from boards.de25nano.dreamcast.wet_area_netlist import Decisions
from boards.de25nano.dreamcast.wet_reset import CORNERS
from scripts.fes_build_common import BuildError


def tsv(rows):
    return "".join("\t".join(map(str, r)) + "\n" for r in rows)


class DiscClearTests(unittest.TestCase):
    def test_driver_loads_and_unwaived_counts(self):
        text = ("; LNT-30023 - Reset Polarity ; Medium ; 2 ; 0 ;\nStatus: FAIL\n; LNT-30023 - Reset Polarity ;\n"
                + "".join("; " + " ; ".join(r) + " ;\n" for r in [clear.HEADER, *clear.ROWS]))
        with patch.object(clear, "DRC_SHA", hashlib.sha256(text.encode()).hexdigest()):
            clear.check_drc(text)
            with self.assertRaises(BuildError):
                clear.check_drc(text + "\n")
        for bad in (text.replace("2 ; 0 ;", "2 ; 1 ;"), text.replace("34 ;", "33 ;"),
                    text.replace("state.POST", "state.IDLE"), text.replace("17]", "16]"),
                    text.replace("SCLR", "ACLR"), text.replace("Number of Inverted", "Number of Other")):
            with patch.object(clear, "DRC_SHA", hashlib.sha256(bad.encode()).hexdigest()), self.assertRaises(BuildError):
                clear.check_drc(bad)
        self.assertEqual(len(clear.FILES), 1160)
        self.assertEqual(disc.report_names() - clear.FILES - {"polarity-cmp.tsv", "polarity-grid.tsv"},
                         {"controller-cmp.tsv", "controller-grid.tsv"} | {f"path-{i:03d}.rpt" for i in range(144)})
        for layout in (road, city):
            self.assertNotIn("polarity-grid.tsv", layout.report_names())
            self.assertNotIn("polarity-cmp.tsv", layout.report_names())

    def test_combined_post_clear_is_not_the_disc_inventory(self):
        text = ("; LNT-30023 - Reset Polarity ; Medium ; 2 ; 0 ;\nStatus: FAIL\n; LNT-30023 - Reset Polarity ;\n"
                + "".join("; " + " ; ".join(r) + " ;\n" for r in [combined_clear.HEADER, *combined_clear.ROWS]))
        with patch.object(combined_clear, "DRC_SHA", hashlib.sha256(text.encode()).hexdigest()):
            combined_clear.check_drc(text)
        for bad in (text.replace("Medium ; 2 ; 0", "Medium ; 2 ; 1"),
                    text.replace("state[3]", "state[5]"), text.replace("written[1]", "written[2]"), text.replace("SCLR", "ACLR")):
            with patch.object(combined_clear, "DRC_SHA", hashlib.sha256(bad.encode()).hexdigest()), self.assertRaises(BuildError):
                combined_clear.check_drc(bad)
        self.assertEqual(len(combined_clear.FILES), 448)
        self.assertNotEqual(combined_clear.DRC_SHA, clear.DRC_SHA)

    def test_both_polarities_for_arbitrary_enable_data_and_previous_value(self):
        b = Decisions()
        for name in (clear.POST, clear.BG):
            sel = b.var(name)
            for positive, signal in ((True, sel), (False, b.invert(sel))):
                clear.mask_equation(b, sel, signal, positive)
                for bad in (0, 1, b.invert(signal), b.var("other"), b.both(signal, b.var("unrelated"))):
                    with self.assertRaises(BuildError):
                        clear.mask_equation(b, sel, bad, positive)

    def test_clear_path_must_reach_packed_storage_at_every_corner(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            root, pin, copy = clear.BG, clear.MATERIAL + "[0]~.comb", clear.MATERIAL + "[0]~hipi"
            sites = {root: "FF_A", pin: "FF_B", copy: "FF_C"}
            sinks = {pin: (root, pin), copy: (root, pin)}
            pins = {(pin, "SCLR"): root}
            base = [("CENSUS", "2688", "16813"), ("ROOT", root, c.CLOCK, "0"), ("ROOT", clear.POST, c.CLOCK, "0"),
                    ("END", pin, c.CLOCK, "tennm_ff", sites[pin]), ("END", copy, c.CLOCK, "tennm_ff_hipi", sites[copy]),
                    ("FROM", pin, root)]
            files, points = set(), []
            for corner, dst, kind in product(sorted(CORNERS), sinks, ("setup", "hold")):
                f = f"path-{len(files):03d}.rpt"
                files.add(f)
                base.append(("PATH", corner, root, pin, c.CLOCK, kind, root, dst, c.CLOCK, c.CLOCK, "0.000",
                             "10.000" if kind == "setup" else "0.000", "0", "0", "1 1 0 0", "0.123", f))
                route = [(root, "none", sites[root]), (root + "|q", "utco", sites[root]),
                         (pin + "|sclr", "ic", sites[pin])]
                if dst == copy:
                    route += [(pin + "|q", "cell", sites[pin]), (copy + "|d", "ic", sites[copy])]
                route.append((dst, "cell", sites[dst]))
                points.extend((f, str(i), *row) for i, row in enumerate(route))
                detail = (f"Path #1: {kind.capitalize()} slack is 0.123\n; From Node ; {root} ;\n; To Node ; {dst} ;\n"
                          f"; Launch Clock ; {c.CLOCK} ;\n; Latch Clock ; {c.CLOCK} ;\n"
                          f"; Worst-Case Operating Conditions ; {corner} ;\n; SDC Exception ; No SDC Exception on Path ;\n"
                          "; Statistics\n; Data Arrival Path ;\n; 1 ; 2 ; ; ; ; ; ; data path ;\n"
                          + "".join(f"; 1 ; 2 ; RR ; {k} ; 1 ; {site} ; FF ; {node} ;\n" for node, k, site in route[1:])
                          + f"; Data Required Path ;\nReport Timing: Found 1 {kind} paths (0 violated).\n")
                (out / f).write_text(detail)
            grid = out / "polarity-grid.tsv"
            source = tsv(base + [("POINT", *p) for p in points])
            with patch.object(clear, "FILES", files), patch.object(clear, "POINT_SHA", c.load_digest(points)):
                grid.write_text(source)
                self.assertEqual(clear.timing(out, sites, sinks, pins), {"setup": "0.123", "hold": "0.123"})
                for bad in (source.replace("1 1 0 0", "1 2 0 0"), source.replace("0.123", "-0.001", 1),
                            source.replace("0.123", "NaN", 1), source.replace("2688", "0"),
                            source.replace(root + "\t" + c.CLOCK + "\t0\n", root + "\t" + c.CLOCK + "\t1\n"),
                            source.replace(tsv([base[-1]]), ""), source.replace("|sclr", "|d")):
                    grid.write_text(bad)
                    with self.assertRaises((BuildError, ValueError)):
                        clear.timing(out, sites, sinks, pins)
                grid.write_text(source)
                for bad in (detail.replace("No SDC Exception on Path", "False Path"), detail.replace("|sclr", "|d"),
                            detail.replace("0.123", "0.124")):
                    (out / f).write_text(bad)
                    with self.assertRaises(ValueError):
                        clear.timing(out, sites, sinks, pins)


class ControllerReadyProofTest(unittest.TestCase):
    def test_city_selection_requires_exact_report_and_payload(self):
        fit = {"fit": {"artifacts": {"linux-boot.core.rbf": routes.CITY_RBF}, "build_record_sha256": routes.CITY_RECORD},
               "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": {"city": "compiled"}}
        with self.assertRaises(BuildError):
            controller_selection(fit, self.drc)
        text = (f"; TMC-20602 - Endpoint Tension ; Low ; {len(city.DRC_ROWS)} ; 0 ;\n"
                "Status: FAIL\n; TMC-20602 - Endpoint Tension ;\n"
                + "".join("; " + " ; ".join(r) + " ;\n" for r in [c.TMC_COLUMNS, *city.DRC_ROWS]))
        self.drc.write_text(text)
        with self.assertRaisesRegex(ValueError, "unknown City controller report"):
            controller_selection(fit, self.drc)
        with patch.object(city, "DRC_SHA", hashlib.sha256(text.encode()).hexdigest()):
            self.assertEqual(controller_selection(fit, self.drc), city.selection(city.DRC_ROWS))
            with self.assertRaises(BuildError):
                controller_selection({}, self.drc)
            for bad in (text.replace("31185", "31186"), text.replace("I27_dff", "I28_dff"),
                        text.replace("5 ; 0", "5 ; 1")):
                self.drc.write_text(bad)
                with self.assertRaises(ValueError):
                    controller_selection(fit, self.drc)

    def test_road_controller_requires_its_own_artifact_and_all_aliases(self):
        fit = {"fit": {"artifacts": {"linux-boot.core.rbf": routes.ROAD_RBF}, "build_record_sha256": routes.ROAD_RECORD},
               "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": {"city": "compiled"}}
        text = ("; TMC-20602 - Endpoint Tension ; Low ; 4 ; 0 ;\nStatus: FAIL\n; TMC-20602 - Endpoint Tension ;\n"
                + "".join("; " + " ; ".join(r) + " ;\n" for r in [c.TMC_COLUMNS, *road.DRC_ROWS]))
        self.drc.write_text(text)
        with self.assertRaisesRegex(ValueError, "unknown City controller report"):
            controller_selection(fit, self.drc)
        with patch.object(road, "DRC_SHA", hashlib.sha256(text.encode()).hexdigest()):
            self.assertEqual(controller_selection(fit, self.drc), road.selection(road.DRC_ROWS))
            for record, payload in ((routes.CITY_RECORD, routes.ROAD_RBF), (routes.ROAD_RECORD, routes.CITY_RBF),
                                    (routes.CITY_RECORD, routes.CITY_RBF)):
                other = {"build_record_sha256": record, "artifacts": {"linux-boot.core.rbf": payload}}
                with self.assertRaises(BuildError):
                    controller_selection(fit | {"fit": other}, self.drc)
        for bad in (text.replace("43238", "43239"), text.replace("I6_dff", "I7_dff"),
                    text.replace("4 ; 0 ;", "4 ; 1 ;")):
            self.drc.write_text(bad)
            with patch.object(road, "DRC_SHA", hashlib.sha256(bad.encode()).hexdigest()), self.assertRaises(ValueError):
                controller_selection(fit, self.drc)

    def test_road_raster_receivers_must_be_bypassed_and_noninverted(self):
        fn = road.FUNCTION
        roles = fn._roles()
        q = fn.LOAD + "_q"
        data = fn.INVERT + "_combout"
        cells = {
            fn.INVERT: ("tennm_lcell_comb", {"extended_lut": '"off"', "shared_arith": '"off"',
                        "lut_mask": "64'hF0F0F0F0F0F0F0F0"}, {"datac": "~" + fn.CONTEXT + "~combout", "combout": data}),
            fn.LOAD: ("tennm_ff", {"is_wysiwyg": '"true"', "power_up": '"dont_care"'},
                      roles.SAFE_FF | {"d": data, "q": q, "sclr": "gnd"}),
        }
        edges = []
        for n, port in fn.control_loads().items():
            pins = roles.SAFE_FF | {"d": "fixture", "q": n + "_q", "sclr": "gnd", port: q}
            if port == "sclr":
                pins["ena"] = n.split("[")[0] + "[0]~0_combout"
            cells[n] = ("tennm_ff", {"is_wysiwyg": '"true"', "power_up": '"low"', "bypassed": '"true"'}, pins)
            edges.append((n, port, False))
        self.assertEqual([sum(p == port for _, p, _ in edges) for port in ("sclr", "ena")], [10, 32])
        fn.check_controls(roles, cells, {q: edges})
        clear, enable = road.CONTROL_ROW[2].removesuffix("|SCLR"), road.CONTROL_ROW[3].removesuffix("|ENA")
        for n, index, key, value in ((fn.INVERT, 2, "datac", fn.CONTEXT + "~combout"),
                                    (fn.LOAD, 2, "clrn", "gnd"), (enable, 1, "bypassed", '"false"'),
                                    (clear, 2, "sclr", "gnd"), (enable, 2, "ena", "~" + q)):
            with self.subTest(n=n), patch.dict(cells[n][index], {key: value}), self.assertRaises(ValueError):
                fn.check_controls(roles, cells, {q: edges})
        for bad in (edges[:-1], edges + [(enable, "sclr", False)], [(*edges[0][:2], True), *edges[1:]]):
            with self.assertRaisesRegex(ValueError, "fanout"):
                fn.check_controls(roles, cells, {q: bad})

    def test_road_native_terminal_and_control_inventory(self):
        fn = road.FUNCTION
        rows = []
        for n, site in road.SITES.items():
            rows.extend([("ATOM", n, "FF", site), ("KEY", n, "BOOL_FF_IS_BYPASSED", "0")])
        rows.extend([("INPUT", fn.LOAD, "1", "D", fn.INVERT, "0", "COMBOUT", "0", "0", "0"),
                     ("OUTPUT", fn.LOAD, "0", "Q", fn.LOAD, "", "42")])
        for n, pin in fn.control_loads().items():
            rows.extend([("CONTROL", n, "site", "1", "0", "0", "0"),
                         ("SINK", fn.LOAD, "0", "1", n, "FF", pin.upper())])
        for n, pin in fn.TERMINAL_PINS:
            rows.append(("SINK", fn._roles().TERMINAL, "0", "1", c.G + "console|vram|" + n, "LCELL_COMB", pin.upper()))
        text = tsv(rows)
        self.native.write_text(text)
        with patch.object(road, "CMP_SHA", c.load_digest(rows)):
            self.assertEqual(len(road.road_loads(self.native)), 49)
            for old, new, reason in (("site\t1", "site\t0", "bypass"), ("site\t1\t0", "site\t1\t1", "inversion"),
                                     ("\tSCLR\n", "\tENA\n", "enable"), ("i447~0", "i447~1", "terminal"),
                                     ("\tD\t", "\tCLK\t", "inventory")):
                self.assertIn(old, text)
                self.native.write_text(text.replace(old, new, 1))
                with self.subTest(old=old), self.assertRaisesRegex(ValueError, reason):
                    road.road_loads(self.native)

    def test_city_ready_copies_and_reset_truth_table(self):
        self.check_ready(city.FUNCTION, 11, 32768)
        self.check_ready(road.FUNCTION, 7, 2048)
        self.check_ready(disc.FUNCTION, 5, 512)

    def test_disc_layout_requires_the_right_sources_and_fifth_clear_copy(self):
        fit = {"fit": {"artifacts": {"linux-boot.core.rbf": routes.DISC_RBF}, "build_record_sha256": routes.DISC_RECORD},
               "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": {"city": "compiled"}}
        text = ("; TMC-20602 - Endpoint Tension ; Low ; 4 ; 0 ;\nStatus: FAIL\n; TMC-20602 - Endpoint Tension ;\n"
                + "".join("; " + " ; ".join(r) + " ;\n" for r in [c.TMC_COLUMNS, *disc.DRC_ROWS]))
        self.drc.write_text(text)
        r = disc.FUNCTION._roles()
        self.assertEqual(set(r.ACTIVE) - {row[0] for row in disc.DRC_ROWS}, {r.RESET_HIPI})
        with patch.object(disc, "DRC_SHA", hashlib.sha256(text.encode()).hexdigest()):
            with self.assertRaises(BuildError):
                controller_selection(fit, self.drc)
            with patch.object(routes, "DISC_SOURCES", f._canonical_digest(fit["city_compiled_sha256"])):
                self.assertEqual(controller_selection(fit, self.drc), disc.selection(disc.DRC_ROWS))
                for field in ("build_record_sha256", "linux-boot.core.rbf"):
                    other = copy.deepcopy(fit)
                    parent = other["fit"] if field == "build_record_sha256" else other["fit"]["artifacts"]
                    parent[field] = "0"*64
                    with self.assertRaises(BuildError):
                        controller_selection(other, self.drc)
                self.drc.write_text(text.replace("~_Duplicate_2", "~_Duplicate_3"))
                with self.assertRaises(ValueError):
                    controller_selection(fit, self.drc)


    def check_ready(self, cls, count, cases):
        r = cls._roles()
        self.assertEqual((len(r.ACTIVE), len(r.HIPI)), (count, count - 1))
        self.assertNotEqual(r.READY, r.RESET_HIPI)
        cells = {}
        for n in r.FFS:
            d, clear = r.D_AND_CLEAR[n]
            params = {"is_wysiwyg": '"true"', "power_up": '"dont_care"'}
            if n == r.CARRIER:
                params["bypassed"] = '"true"'
            cells[n] = ("tennm_ff", params, r.SAFE_FF | {"d": d, "q": r.Q[n], "sclr": clear})
        idle = r.G + "console|vram|state.IDLE"
        for name, q in ((idle, idle + "~q"), (idle + "~DUPLICATE", idle + "~DUPLICATE_q")):
            cells[name] = ("tennm_ff", {"is_wysiwyg": '"true"', "power_up": '"low"'},
                           r.SAFE_FF | {"q": q, "sclr": "gnd", "d": r.G + "console|vram|" + cls.IDLE_D})

        def lut(n, mask, out, **pins):
            conf = {"extended_lut": '"off"', "shared_arith": '"off"', "lut_mask": "64'h" + mask}
            base = dict.fromkeys(["data"+i for i in "abcdefgh"] + ["cin", "sharein"], "gnd")
            cells[n] = ("tennm_lcell_comb", conf,
                        base | dict(cout="", shareout="", sumout="", combout=out) | pins)

        lut(r.VIDEO, "000F000F000F000F", r.VID_Q, datac="~" + r.RELEASE, datad="~" + r.Q[r.READY])
        if cls is disc.FUNCTION:
            self.assertEqual(r.IDLE_Q, idle + "~q")
            for n, clrn in ((r.RELEASE, "~" + r.G + "fabric_reset|async_reset_n~combout"), (r.READY_IN, r.RELEASE)):
                cells[n] = ("tennm_ff", {"is_wysiwyg": '"true"', "power_up": '"dont_care"'},
                            r.SAFE_FF | {"d": n[:-3]+"[0]", "q": n, "clrn": clrn, "sclr": "gnd"})
            lut(r.WIRE, "FF00FF00FF00FF00", r.WIRE_Q, datad="~" + r.RELEASE)
            lut(cls.MASK0, "00000F0F00000F0F", cls.MASK0+"_combout", datac="~" + r.RELEASE, datae="~" + r.READY_IN)
            lut(cls.MASK1, "0505050505050505", cls.MASK1+"_combout", dataa="~" + r.C0, datac="~" + r.RELEASE)
            lut(r.VIDEO_CLEAR, "FAFAFAFAFAFAFAFA", r.VCLEAR_Q, dataa="~" + r.Q[r.RESET_HIPI], datac="~" + r.RELEASE)
            lut(r.TERMINAL, "FFAAFFAAFFAAFFAA", r.TERMINAL + "~combout", dataa="~" + r.VID_Q, datad="~" + r.IDLE_Q)
            clear_pin, terminal_pin = "dataa", "dataa"
        elif cls is road.FUNCTION:
            self.assertEqual(r.IDLE_Q, idle + "~q")
            lut(r.WIRE, "F0F0F0F0F0F0F0F0", r.WIRE_Q, datac="~" + r.RELEASE)
            lut(r.VIDEO_CLEAR, "FFFFF0F0FFFFF0F0", r.VCLEAR_Q, datac="~" + r.Q[r.RESET_HIPI], datae="~" + r.RELEASE)
            lut(r.TERMINAL, "FFFFAAAAFFFFAAAA", r.TERMINAL + "~combout", dataa="~" + r.IDLE_Q, datae="~" + r.VID_Q)
            clear_pin, terminal_pin = "datac", "datae"
        else:
            self.assertEqual(r.IDLE_Q, idle + "~DUPLICATE_q")
            lut(r.WIRE, "FF00FF00FF00FF00", r.WIRE_Q, datad="~" + r.RELEASE)
            lut(r.VIDEO_CLEAR, "FFF0FFF0FFF0FFF0", r.VCLEAR_Q, datac="~" + r.RELEASE, datad="~" + r.Q[r.RESET_HIPI])
            lut(r.TERMINAL, "FFFFF0F0FFFFF0F0", r.TERMINAL + "~combout", datac="~" + r.VID_Q, datae="~" + r.IDLE_Q)
            clear_pin, terminal_pin = "datad", "datac"
        model = ({}, ["data"+k for k in "abcdef"], {(0,0): 0, (0,1): 0, (1,0): 1, (1,1): 0})
        self.assertEqual(len(cls._evaluate(cells, model)), cases)
        mutations = [(r.CARRIER, "sclr", "vcc" if cls.MASKED else "gnd"), (r.HIPI[0], "d", r.C0),
                                 (r.VIDEO, "datad", r.Q[r.READY]), (r.VIDEO_CLEAR, clear_pin, "~" + r.Q[r.READY]),
                                 (idle + "~DUPLICATE", "d", r.C0), (r.TERMINAL, terminal_pin, r.VID_Q)]
        if cls.MASKED:
            mutations += [(cls.MASK0, "datac", "gnd"), (cls.MASK1, "dataa", "~" + r.READY_IN),
                          (r.READY_IN, "clrn", "vcc"), (r.RELEASE, "clk", "gnd"),
                          (r.RESET_HIPI, "d", r.C0), (r.LAB, "ena", "gnd")]
        for node, pin, value in mutations:
            other = copy.deepcopy(cells)
            other[node][2][pin] = value
            with self.subTest(node=node), self.assertRaises(ValueError):
                cls._evaluate(other, model)

    def test_replica_nomination_requires_literal_unwaived_complete_shape(self):
        def write(rows, summary=True):
            self.drc.write_text(f"; TMC-20602 - Endpoint Tension ; Low ; {len(rows)} ; {int(not summary)} ;\n"
                                "Status: FAIL\n; TMC-20602 - Endpoint Tension ;\n"
                                + "".join("; " + " ; ".join(r) + " ;\n" for r in [c.TMC_COLUMNS, *rows]))
        rows = [list(r) for r in replica.DRC_ROWS]
        write(rows)
        self.assertEqual(c.advisory(self.drc), replica.selection(rows))
        for selected, summary in ((rows[:-1], True), (rows, False),
                                  (rows + [[c.BASE, *rows[0][1:]]], True),
                                  ([rows[0], rows[1], [rows[2][0], '(64, 18)', *rows[2][2:]]], True)):
            with self.subTest(rows=selected, unwaived=summary), self.assertRaises(ValueError):
                write(selected, summary)
                c.advisory(self.drc)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.out = root / "reports"
        self.out.mkdir()
        self.native = self.out / "native.tsv"
        self.drc = root / "native-drc.rpt"
        self.target = c.G + "console|fixture"
        self.enterContext(patch.object(c, "LOADS", (1, c.load_digest([(self.target, c.CLOCK)]))))
        drc = [[c.ALIAS, "(72, 25)", "1", "(67, 20)", "18", "115803", ""],
               [c.BASE, "(72, 25)", "37622", "(62, 24)", "35", "1344088", ""]]
        self.drc.write_text(
            "; TMC-20602 - Endpoint Tension ; Low ; 2 ; 0 ;\nStatus: FAIL\n"
            "; TMC-20602 - Endpoint Tension ;\n"
            + "".join("; " + " ; ".join(r) + " ;\n" for r in [c.TMC_COLUMNS, *drc]))
        a = {n: i + 10 for i, n in enumerate(sorted(c.ATOMS))}
        sites = {n: f"FF_X{i}_Y2_N3" for n, i in a.items()}
        sites[c.ALIAS] = "BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35"
        rows = [("ATOM", n, a[n], "IOPLL" if n == c.PLL else "LCELL_COMB" if n in (c.WIRE, c.LUT) else "FF", sites[n])
                for n in sorted(c.ATOMS)]
        rows += [("KEY", n, k, int(n == c.CARRIER and k == "BOOL_FF_IS_BYPASSED"))
                 for n in (c.STAGE, c.BASE, c.CARRIER, c.ALIAS, c.RESET)
                 for k in ("BOOL_FF_IS_BYPASSED", "BOOL_IS_LATCH", "BOOL_IS_TRANSPARENT", "BOOL_IS_TBFF")]
        rows += [("KEY", c.ALIAS, "ENUM_PHYS_MODE", "HIPI"),
                 ("KEY", c.WIRE, "oport_lutmask", "FF00FF00FF00FF00"),
                 ("KEY", c.LUT, "oport_lutmask", "F0F00000F0F"),
                 ("KEY", c.PLL, "oport_51", c.PLL + "~O_OUT_CLK1")]
        def pin(dst, i, typ, src, p=0):
            return ("INPUT", dst, i, typ, "" if src is None else f"{a[src]} {p}", 0, 0, 0)
        rows.extend(pin(n, 0, "CLK", c.PLL, 51) for n in (c.BASE, c.CARRIER, c.ALIAS))
        for n in (c.BASE, c.CARRIER):
            rows.extend([pin(n, 1, "D", c.STAGE), pin(n, 5, "SCLR", c.WIRE)])
        rows.extend([pin(c.BASE, 7, "ENA", None), pin(c.ALIAS, 1, "D", c.CARRIER),
                     pin(c.WIRE, 3, "DATAD", c.RESET), pin(c.LUT, 2, "DATAC", c.RESET), pin(c.LUT, 4, "DATAE", c.ALIAS)])
        rows.extend([("OUTPUT", c.ALIAS, 0, "Q", c.ALIAS, a[c.LUT], 4),
                     ("OUTPUT", c.CARRIER, 0, "Q", c.CARRIER, a[c.ALIAS], 1),
                     ("STA", c.ALIAS, "tennm_ff_hipi", sites[c.ALIAS]),
                     ("STA", c.CARRIER, "tennm_ff", sites[c.CARRIER]),
                     ("PIN", c.ALIAS, c.ALIAS + "|d"), ("PIN", c.ALIAS, c.ALIAS + "|clk"),
                     ("ROOT", c.ALIAS + "|d", c.STAGE), ("ROOT", c.ALIAS + "|d", c.RESET),
                     ("ROOT", c.ALIAS + "|clk", c.CLOCK_ROOT), ("QCOUNT", 1), ("ASYNC", 0), ("Q", self.target, c.CLOCK)])
        rows.extend(("CLOCK", n, c.CLOCK, "10.000") for n in (c.ALIAS, c.STAGE, c.RESET))
        rows.extend(("EDGE", *v) for v in (
            (c.STAGE + "|q", c.CARRIER + "|d", "synchronous", "IC", 0, "positive"),
            (c.CARRIER + "|d", c.CARRIER + "|q", "asynchronous", "CELL", 0, "positive"),
            (c.CARRIER + "|sclr", c.CARRIER + "|q", "asynchronous", "CELL", 0, "unknown"),
            (c.CARRIER + "|q", c.ALIAS + "|d", "synchronous", "IC", 0, "negative"),
            (c.ALIAS + "|q", c.LUT + "|datae", "synchronous", "IC", 0, "positive"),
        ))
        for i, (corner, role, kind) in enumerate(sorted(c.TIMING_KEYS)):
            source = c.ROLES[role]
            target = self.target if role == "out" else c.ALIAS
            rpt = f"arc-{i:02d}.rpt"
            rows.append(("TIME", corner, role, kind, source, target, c.CLOCK, c.CLOCK, "0.000",
                         "10.000" if kind == "setup" else "0.000", 0, 0, "1 1 0 0", "0.250", 1, rpt))
            points = [(source + "|q", "utco", sites[source])]
            if role == "reset":
                points.extend([(c.WIRE + "|datad", "ic", sites[c.WIRE]), (c.WIRE + "|combout", "cell", sites[c.WIRE])])
            if role != "out":
                points.extend([(c.CARRIER + ("|d" if role == "data" else "|sclr"), "ic", sites[c.CARRIER]),
                               (c.CARRIER + "|q", "cell", sites[c.CARRIER]), (c.ALIAS + "|d", "ic", sites[c.ALIAS])])
            rows.extend(("POINT", corner, role, kind, j, *v) for j, v in enumerate(points))
            vals = {"Worst-Case Operating Conditions": corner, "From Node": source, "To Node": target,
                    "Launch Clock": c.CLOCK, "Latch Clock": c.CLOCK, "Slack": "0.250",
                    "SDC Exception": "No SDC Exception on Path"}
            (self.out / rpt).write_text(f"Report Timing: Found 1 {kind} paths (0 violated).\n"
                                        + "; Slack ; From Node ; To Node ;\n"
                                        + f"Path #1: {kind.capitalize()} slack is 0.250\n"
                                        + "".join(f"; {name} ; {v} ;\n" for name, v in vals.items()))
        self.native.write_text(tsv(rows))

    def tamper(self, old, new, pattern="physical|timing|inventory|bypass|path|edge|polarity"):
        text = self.native.read_text()
        self.assertIn(old, text)
        self.native.write_text(text.replace(old, new, 1))
        with self.assertRaisesRegex(ValueError, pattern):
            c.inspect(self.out, self.drc)

    def test_exact_native_shape_still_cannot_admit_functional_polarity(self):
        proof = c.inspect(self.out, self.drc)
        self.assertEqual(proof["timed_arcs"], 24)
        self.assertTrue(proof["physical_stage_identity"])
        self.assertNotIn("functional_polarity_proven", proof)

    def test_active_carrier_would_add_stage(self):
        self.tamper(f"KEY\t{c.CARRIER}\tBOOL_FF_IS_BYPASSED\t1", f"KEY\t{c.CARRIER}\tBOOL_FF_IS_BYPASSED\t0")

    def test_negative_route_edge_must_not_be_relabelled(self):
        self.tamper("\tIC\t0\tnegative", "\tIC\t0\tpositive")

    def test_constant_or_hidden_extra_port_fails(self):
        self.tamper(f"KEY\t{c.CARRIER}", f"INPUT\t{c.ALIAS}\t9\tENA\t\t0\t0\t1\nKEY\t{c.CARRIER}")

    def test_reset_transform_must_arrive_through_wirecell(self):
        self.tamper(f"\t{c.WIRE}|datad\t", f"\t{c.WIRE}|datac\t")

    def test_drc_is_literal_and_not_a_whitelist(self):
        self.drc.write_text(self.drc.read_text().replace("(72, 25)", "(70, 25)"))
        with self.assertRaisesRegex(ValueError, "exact unwaived controller base and alias"):
            c.inspect(self.out, self.drc)

    def test_no_folded_row_leaves_clean_and_legacy_review_unchanged(self):
        for body in ("report without timing-advisory data\n",
                     "; TMC-20602 - Endpoint Tension ; Low ; 0 ; 0 ;\n",
                     f"; {c.BASE} ; (72, 25) ;\n; {c.BASE}~DUPLICATE ; (72, 25) ;\n"):
            self.drc.write_text(body)
            self.assertIsNone(c.advisory(self.drc))

    def test_unknown_decorated_controller_and_missing_related_base(self):
        original = self.drc.read_text()
        self.drc.write_text(original.replace(c.ALIAS, c.BASE + "~SOMETHING_ELSE"))
        with self.assertRaisesRegex(ValueError, "unknown controller fitted alias"):
            c.advisory(self.drc)
        self.drc.write_text(original.replace(f"; {c.BASE} ;", "; unrelated_state ;"))
        with self.assertRaisesRegex(ValueError, "exact unwaived controller base and alias"):
            c.advisory(self.drc)

    def test_missing_full_report_and_mismatched_corner_grid(self):
        file = self.out / "arc-00.rpt"
        original = file.read_text()
        file.unlink()
        with self.assertRaisesRegex(ValueError, "unexpected report inventory"):
            c.inspect(self.out, self.drc)
        file.write_text(original.replace("Worst-Case Operating Conditions", "Some Operating Conditions"))
        with self.assertRaisesRegex(ValueError, "missing or ambiguous full timing detail"):
            c.inspect(self.out, self.drc)

    def test_signed_outgoing_slack_cannot_be_ignored(self):
        text = self.native.read_text().splitlines()
        index = next(i for i, row in enumerate(text) if row.startswith("TIME\t") and "\tout\thold\t" in row)
        text[index] = text[index].replace("\t0.250\t", "\t-0.250\t")
        self.native.write_text("\n".join(text) + "\n")
        with self.assertRaisesRegex(ValueError, "negative slack"):
            c.inspect(self.out, self.drc)

    def test_native_constraints_cannot_cut_a_verified_path(self):
        rpt = self.out / "arc-00.rpt"
        rpt.write_text(rpt.read_text().replace("No SDC Exception on Path", "set_false_path"))
        with self.assertRaisesRegex(ValueError, "detail disagreement or exception"):
            c.inspect(self.out, self.drc)


class ControllerEdaBindingTest(unittest.TestCase):
    def test_only_exact_private_eda_diagnostics_may_change(self):
        base = '_compiler/golden_top/_flat/26.3.0/'
        route = base + 'final/1/routing.qdb'
        log = base + 'legacy/1/runlog.db'
        cache = base + '_all/1/report.cmp.rdb'
        message = base + 'legacy/1/golden_top.eda.qmsgdb'
        original = {'fit': {'compiled_database': {route: 'route', log: 'old-log', cache: 'old-cache'},
                            'artifacts': {'fitted': 'hash'}}, 'policy': 'unchanged'}
        exported = copy.deepcopy(original)
        compiled = exported['fit']['compiled_database']
        compiled.update({message: 'new-msg', log: 'new-log', cache: 'new-cache'})

        def binding(path):
            return original if path == 'original' else exported

        with patch('boards.de25nano.dreamcast.signoff.bindings', side_effect=binding):
            self.assertEqual(controller_eda_binding('original', 'copy'), {
                'added': {message: 'new-msg'}, 'changed': {log: ['old-log', 'new-log'],
                                                        cache: ['old-cache', 'new-cache']}})
            compiled[route] = 'changed-route'
            with self.assertRaisesRegex(BuildError, 'outside its known diagnostics'):
                controller_eda_binding('original', 'copy')
            compiled[route] = 'route'
            compiled['foreign-artifact'] = 'another-object'
            with self.assertRaisesRegex(BuildError, 'outside its known diagnostics'):
                controller_eda_binding('original', 'copy')
            del compiled['foreign-artifact']
            exported['fit']['artifacts']['fitted'] = 'replacement'
            with self.assertRaisesRegex(BuildError, 'outside its known diagnostics'):
                controller_eda_binding('original', 'copy')


class ControllerFunctionalTest(unittest.TestCase):
    def test_exact_polarity_and_single_edge_recurrence(self):
        order = tuple('data' + bit for bit in 'abcdef')

        def lut(mask, output, **inputs):
            return ['tennm_lcell_comb', {'lut_mask': mask},
                    dict(dict.fromkeys(order, 'gnd'), combout=output, **inputs)]

        def ff(d, q, clear='clear_wire'):
            return ['tennm_ff', {}, dict(d=d, q=q, sclr=clear, sclr1='gnd')]

        cells = {
            f.WIRE: lut("64'hFF00FF00FF00FF00", 'clear_wire', datad='~' + f.RELEASE),
            f.C0: ff('ready_in', f.C0), f.C1: ff(f.C0, f.C1), f.CARRIER: ff(f.C0, 'carrier_q'),
            f.ALIAS: ff('carrier_q', 'alias_q', clear='gnd'),
            f.VIDEO: lut("64'h00000F0F00000F0F", 'video_guard', datac='~' + f.RELEASE, datae='~alias_q'),
            f.TERMINAL: lut("64'hFAFAFAFAFAFAFAFA", 'consumer', dataa='~video_guard', datac='~' + f.IDLE),
        }
        ff_table = {(d, clear): d & (1 ^ clear) for d in (0, 1) for clear in (0, 1)}
        table = f._evaluate(cells, order, ff_table)
        self.assertEqual(len(table), 32)
        self.assertEqual(f._canonical_digest(table),
                         '509a097ff7bd5a80ebd815071d6d6bfa3040ed0c1ced14337d1d072805f8effe')
        with self.subTest('consumer inversion lost'):
            bad = copy.deepcopy(cells)
            bad[f.TERMINAL][2]['dataa'] = 'video_guard'
            with self.assertRaisesRegex(ValueError, 'VRAM reset polarity'):
                f._evaluate(bad, order, ff_table)
        with self.subTest('copy follows the active base stage instead of bypass'):
            bad = copy.deepcopy(cells)
            bad[f.ALIAS][2]['d'] = f.C1
            with self.assertRaisesRegex(ValueError, 'fitted state or extra active edge'):
                f._evaluate(bad, order, ff_table)


if __name__ == "__main__":
    unittest.main()
