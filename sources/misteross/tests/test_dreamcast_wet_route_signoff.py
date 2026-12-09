"""Portable exact-shape and perturbation tests for fitted wet route evidence."""
import shutil
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_routes_signoff as w


def drc(*rows, count=None, waived=0):
    return (
        f"; FLP-40006 - Pipeline ; Low ; {len(rows) if count is None else count} ; {waived} ;\n"
        "Status: FAIL\n; FLP-40006 - Pipeline ;\n"
        + "".join("; " + " ; ".join(r) + " ;\n" for r in (w.COLUMNS, *rows))
    )


def cmp_rows(copies):
    rows = []
    for i, role in enumerate(sorted(copies)):
        for j, name in enumerate((role, role + w.COPY)):
            atom = 2 * i + j
            data = str(230 + i)
            rows.extend((
                ("REG", role, name, str(atom), "FF", f"FF_X1_Y2_N{atom}"),
                ("IN", role, name, "0", "CLK", "", "0", "0", "0", "500", "51",
                 w.HOLLY_PLL, w.HOLLY_PLL + "~O_OUT_CLK1"),
                ("IN", role, name, "1", "D", "", "0", "0", "0", data, "0", role + "~comb", role + "~comb"),
                ("IN", role, name, "2", "ENA", "", "0", "0", "0", "600", "0", role + "~ena", role + "~ena"),
            ))
    return "".join("\t".join(r) + "\n" for r in rows)


class WetRouteSignoff(unittest.TestCase):
    def test_exact_bus_dispatch_and_no_waiver(self):
        wet = [w.BUS, "-1", "8.779", "144", ""]
        near = [w.BUS+"_copy", "-1", "8.779", "144", ""]
        self.assertEqual(w.split_flp_rows(drc(wet, near)), ([near], wet))
        for bad in (drc(wet, wet), drc(wet, count=0), drc(wet, waived=1),
                    drc([*wet[:3],"143",""]), drc([*wet[:4],"Yes"])):
            with self.subTest(drc=bad), self.assertRaises(ValueError):
                w.split_flp_rows(bad)

    def test_exact_projection_and_mutations(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            inv = [("role","register","clocks")]
            cone = [("role","register","direction","peer")]
            paths = [("corner","role","kind","source","sink","from_clock","to_clock","slack_ns")]
            for lane in range(16):
                for bit in range(9):
                    key=f"[{lane}][{bit}]"
                    reg = [w.W+role+key for role in w.ROLES]
                    data=f"{w.A}data[{bit if bit<5 else bit+3}]" + ("~DUPLICATE" if bit==7 else "")
                    byte=w.A+("lanes[0]" if bit<5 else "lanes[1]~DUPLICATE")
                    srcs=[[data,byte,w.A+"write_access",w.A+"state.REGISTERS"],
                          [reg[0],w.A+"dry_audio.with_dsp_voice.mixer|state.IDLE~DUPLICATE"],
                          [reg[1],w.A+"dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM"]]
                    for role,r,ins,out in zip(w.ROLES,reg,srcs,reg[1:]+[w.W+"output_mix|controls"+key]):
                        inv.append((role,r,w.H))
                        cone.append((role,r,"to",out))
                        cone.extend((role,r,"from",source) for source in ins)
                    for corner in w.CORNERS:
                        for k in ("setup","hold"):
                            for role,s,t in zip(("mmio_to_frame","frame_to_accepted"),reg,reg[1:]):
                                paths.append((corner,role,k,s,t,w.H,w.H,"0.104"))
            for name,rows in zip(("register-inventory.tsv","register-cones.tsv","paths.tsv"),(inv,cone,paths)):
                (root/name).write_text("".join("\t".join(r)+"\n" for r in rows))
            cmp = root / "mixer-cmp.tsv"
            old_copies = {w.A + "data[10]", w.A + "lanes[1]", w.IDLE}
            cmp.write_text(cmp_rows(old_copies))
            self.assertEqual(w.inspect(root)["timing_rows"],2304)
            for name,old,new in (
                ("register-cones.tsv","|controls[0][0]","|controls[1][0]"),
                ("register-cones.tsv","|data[0]","|data[1]"),
                ("register-cones.tsv","|data[0]","|data[0]~DUPLICATE"),
                ("register-inventory.tsv",w.H,"foreign-clock"),
                ("paths.tsv","\t0.104","\t-0.104"),
                ("paths.tsv","frame_routes[0][0]","frame_routes[1][0]"),
            ):
                p=root/name
                text=p.read_text()
                self.assertIn(old,text)
                p.write_text(text.replace(old,new,1))
                with self.subTest(file=name,mutation=new), self.assertRaises(ValueError):
                    w.inspect(root)
                p.write_text(text)

            graph = root / "register-cones.tsv"
            old_graph = graph.read_text()
            fresh_copies = old_copies - {w.A + "lanes[1]"} | {w.A + "data[2]", w.A + "data[8]", w.A + "write_access"}
            graph.write_text(old_graph.replace("|lanes[1]~DUPLICATE\n", "|lanes[1]\n")
                             .replace("|write_access\n", "|write_access~DUPLICATE\n")
                             .replace("|data[2]\n", "|data[2]~DUPLICATE\n")
                             .replace("|data[8]\n", "|data[8]~DUPLICATE\n"))
            with self.assertRaises(ValueError):
                w.inspect(root)
            fresh_cmp = cmp_rows(fresh_copies)
            cmp.write_text(fresh_cmp)
            self.assertEqual(w.inspect(root)["validated_source_replicas"], sorted(r + w.COPY for r in fresh_copies))
            for old, new in (("\t600\t0\t", "\t601\t0\t"), ("\tENA\t\t0\t0\t0", "\tENA\t\t0\t0\t1"),
                             ("~O_OUT_CLK1", "~O_OUT_CLK0"), ("FF_X1_Y2_N1", "FF_X1_Y2_N0")):
                cmp.write_text(fresh_cmp.replace(old, new, 1))
                with self.subTest(cmp=new), self.assertRaises(ValueError):
                    w.inspect(root)
            cmp.write_text(fresh_cmp)

            # The a620 fitted topology has the one specific OUTPUT_PCM replica
            # on all 144 accepted-route updates, not a lane/epoch replacement.
            pcm = w.A + "dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM"
            cloned_pcm = pcm + w.COPY
            direct_graph = graph.read_text()
            self.assertEqual(direct_graph.count("\tfrom\t" + pcm + "\n"), 144)
            cloned_graph = direct_graph.replace("\tfrom\t" + pcm + "\n",
                                                "\tfrom\t" + cloned_pcm + "\n")
            graph.write_text(cloned_graph)
            with self.assertRaises(ValueError):
                w.inspect(root)  # Existing eligible replicas are not proof for this replica.
            all_copies = fresh_copies | {pcm}
            cloned_cmp = cmp_rows(all_copies)
            cmp.write_text(cloned_cmp)
            physical = w.inspect(root)
            self.assertEqual(physical["timing_rows"], 2304)
            self.assertEqual(physical["exact_route_output_mappings"], 432)
            self.assertEqual(physical["validated_source_replicas"], sorted(r + w.COPY for r in all_copies))

            leaf = ("accepted_routes", w.W + "accepted_routes[0][0]", "from")
            line = "\t".join((*leaf, cloned_pcm)) + "\n"
            self.assertEqual(cloned_graph.count(line), 1)
            for name, substitute in (
                ("unknown fitted suffix", "\t".join((*leaf, pcm + "~DUPLICATE_1")) + "\n"),
                ("missing capture predicate", ""),
                ("simultaneous original and copy", line + "\t".join((*leaf, pcm)) + "\n"),
            ):
                graph.write_text(cloned_graph.replace(line, substitute, 1))
                with self.subTest(pcm_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(cloned_graph.replace("\tfrom\t" + w.W + "frame_routes[0][0]\n",
                                                  "\tfrom\t" + w.W + "frame_routes[0][1]\n", 1))
            with self.assertRaises(ValueError):
                w.inspect(root)  # The correct role cannot admit a crossed route data lane.
            graph.write_text(cloned_graph)

            for pin, column, replacement in (("D", 10, "7"), ("ENA", 8, "1"), ("CLK", 10, "50")):
                needle = "\t".join(("IN", pcm, cloned_pcm, {"CLK":"0", "D":"1", "ENA":"2"}[pin], pin)) + "\t"
                lines = [r.split("\t") for r in cloned_cmp.splitlines() if r.startswith(needle)]
                self.assertEqual(len(lines), 1)
                before = "\t".join(lines[0]) + "\n"
                lines[0][column] = replacement
                cmp.write_text(cloned_cmp.replace(before, "\t".join(lines[0]) + "\n", 1))
                with self.subTest(pcm_physical_pin=pin), self.assertRaises(ValueError):
                    w.inspect(root)
            cmp.write_text(cloned_cmp)

            # f622 uses data[11]~DUPLICATE on every bit-8 MMIO route.
            # No other data bit gains an alias through this proof.
            data11 = w.A + "data[11]"
            data11_copy = data11 + w.COPY
            data11_lanes = {
                "\t".join(("wet_routes", w.W + f"wet_routes[{lane}][8]", "from", data11))
                for lane in range(16)
            }
            self.assertEqual({row for row in direct_graph.splitlines() if row.endswith("\t" + data11)},
                             data11_lanes)
            data11_graph = direct_graph.replace("\tfrom\t" + data11 + "\n",
                                               "\tfrom\t" + data11_copy + "\n")
            data11_cmp = cmp_rows(fresh_copies | {data11})
            graph.write_text(data11_graph)
            cmp.write_text(fresh_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)  # Name alone cannot replace physical proof.
            cmp.write_text(data11_cmp)
            verified = w.inspect(root)
            self.assertIn(data11_copy, verified["validated_source_replicas"])
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))

            bit8 = "\t".join(("wet_routes", w.W + "wet_routes[0][8]", "from", data11_copy)) + "\n"
            bit7_data = "\t".join(("wet_routes", w.W + "wet_routes[0][7]", "from",
                                   w.A + "data[10]" + w.COPY)) + "\n"
            for name, old, new in (
                ("second alias", bit8, bit8 + bit8.rstrip("\n") + "_1\n"),
                ("base plus replica", bit8, bit8 + bit8.replace(data11_copy, data11)),
                ("wrong logical bit", bit7_data, bit7_data.replace(w.A + "data[10]" + w.COPY, data11_copy)),
            ):
                self.assertIn(old, data11_graph)
                graph.write_text(data11_graph.replace(old, new, 1))
                with self.subTest(data11_route=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data11_graph)
            for pin, column, replacement in (("D", 10, "7"), ("ENA", 8, "1")):
                needle = "\t".join(("IN", data11, data11_copy, {"D":"1", "ENA":"2"}[pin], pin)) + "\t"
                lines = [r.split("\t") for r in data11_cmp.splitlines() if r.startswith(needle)]
                self.assertEqual(len(lines), 1)
                before = "\t".join(lines[0]) + "\n"
                lines[0][column] = replacement
                cmp.write_text(data11_cmp.replace(before, "\t".join(lines[0]) + "\n", 1))
                with self.subTest(data11_physical_pin=pin), self.assertRaises(ValueError):
                    w.inspect(root)

            data9 = w.A + "data[9]"
            data9_copy = data9 + w.COPY
            data9_graph = direct_graph.replace("\tfrom\t" + data9 + "\n", "\tfrom\t" + data9_copy + "\n")
            self.assertEqual(data9_graph.count("\tfrom\t" + data9_copy + "\n"), 16)
            graph.write_text(data9_graph)
            cmp.write_text(fresh_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)
            data9_cmp = cmp_rows(fresh_copies | {data9})
            cmp.write_text(data9_cmp)
            verified = w.inspect(root)
            self.assertIn(data9_copy, verified["validated_source_replicas"])
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))
            for name in (data9 + "~DUPLICATE_1", w.A + "data[8]" + w.COPY):
                graph.write_text(data9_graph.replace("\tfrom\t" + data9_copy + "\n",
                                                     "\tfrom\t" + name + "\n", 1))
                with self.subTest(data9_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data9_graph)
            entr = "\t".join(("IN", data9, data9_copy, "2", "ENA")) + "\t"
            old = next(line for line in data9_cmp.splitlines() if line.startswith(entr))
            cmp.write_text(data9_cmp.replace(old, old.replace("\t600\t0\t", "\t601\t0\t"), 1))
            with self.assertRaisesRegex(ValueError, "different physical inputs"):
                w.inspect(root)
            # c2cc selects the exact data[4] replica on all sixteen bit-4
            # routes. Keep the data[9] physical proof live in the same graph.
            data4 = w.A + "data[4]"
            data4_copy = data4 + w.COPY
            expected_lanes = {
                "\t".join(("wet_routes", w.W + f"wet_routes[{lane}][4]", "from", data4))
                for lane in range(16)
            }
            self.assertEqual({row for row in data9_graph.splitlines() if row.endswith("\t" + data4)},
                             expected_lanes)
            data4_graph = data9_graph.replace("\tfrom\t" + data4 + "\n",
                                              "\tfrom\t" + data4_copy + "\n")
            graph.write_text(data4_graph)
            cmp.write_text(data9_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)
            data4_cmp = cmp_rows(fresh_copies | {data4, data9})
            cmp.write_text(data4_cmp)
            verified = w.inspect(root)
            self.assertEqual(verified["validated_source_replicas"],
                             sorted(r + w.COPY for r in fresh_copies | {data4, data9}))
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))

            bit4 = "\t".join(("wet_routes", w.W + "wet_routes[0][4]", "from", data4_copy)) + "\n"
            bit3 = "\t".join(("wet_routes", w.W + "wet_routes[0][3]", "from", w.A + "data[3]")) + "\n"
            for name, old, new in (
                ("unknown fitted suffix", bit4, bit4.replace(data4_copy, data4_copy + "_1")),
                ("other lane bit", bit3, bit3.replace(w.A + "data[3]", data4_copy)),
            ):
                self.assertIn(old, data4_graph)
                graph.write_text(data4_graph.replace(old, new, 1))
                with self.subTest(data4_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data4_graph)
            for pin, port, column, replacement in (("CLK", "0", 9, "501"), ("D", "1", 9, "7"),
                                                   ("ENA", "2", 9, "601"), ("D", "1", 8, "1")):
                needle = "\t".join(("IN", data4, data4_copy, port, pin)) + "\t"
                line, = [r for r in data4_cmp.splitlines() if r.startswith(needle)]
                fields = line.split("\t")
                self.assertNotEqual(fields[column], replacement)
                fields[column] = replacement
                cmp.write_text(data4_cmp.replace(line, "\t".join(fields), 1))
                with self.subTest(data4_pin=pin, replacement=replacement), \
                     self.assertRaisesRegex(ValueError, "different physical inputs"):
                    w.inspect(root)
            # Even equal CMP inputs are insufficient if the data pin is
            # undriven on both FFs.
            no_d = []
            for line in data4_cmp.splitlines():
                fields = line.split("\t")
                if fields[0:2] == ["IN", data4] and fields[4] == "D":
                    fields[9:] = ["", "", "", ""]
                no_d.append("\t".join(fields))
            cmp.write_text("\n".join(no_d) + "\n")
            with self.assertRaisesRegex(ValueError, "physical data driver"):
                w.inspect(root)

            # b4dfa15 uses lane 0's replica for the 80 low-byte routes
            # and data bit 1's replica for 16 routes. Require both proofs.
            roles = {w.A + "lanes[0]": 80, w.A + "data[1]": 16}
            exact_graph = direct_graph
            for source, count in roles.items():
                direct = "\tfrom\t" + source + "\n"
                self.assertEqual(exact_graph.count(direct), count)
                exact_graph = exact_graph.replace(direct, "\tfrom\t" + source + w.COPY + "\n")
            graph.write_text(exact_graph)
            proven = fresh_copies | roles.keys()
            exact_cmp = cmp_rows(proven)
            for source in roles:
                cmp.write_text(cmp_rows(proven - {source}))
                with self.subTest(missing_copy=source), self.assertRaisesRegex(ValueError, "physical mixer FF inventory"):
                    w.inspect(root)
            cmp.write_text(exact_cmp)
            physical = w.inspect(root)
            self.assertEqual((physical["exact_route_output_mappings"], physical["timing_rows"]), (432, 2304))
            self.assertEqual(physical["validated_source_replicas"], sorted(role + w.COPY for role in proven))
            for source, bit in ((w.A + "lanes[0]", 5), (w.A + "data[1]", 2)):
                prefix = "\t".join(("wet_routes", w.W + f"wet_routes[0][{bit}]", "from")) + "\t"
                original = w.A + ("lanes[1]" if bit == 5 else "data[2]" + w.COPY)
                self.assertIn(prefix + original + "\n", exact_graph)
                graph.write_text(exact_graph.replace(prefix + original + "\n", prefix + source + w.COPY + "\n", 1))
                with self.subTest(wrong_copy=source), self.assertRaisesRegex(ValueError, "fitted source differs"):
                    w.inspect(root)
            graph.write_text(exact_graph)
            for source in roles:
                needle = "\t".join(("IN", source, source + w.COPY, "1", "D")) + "\t"
                line, = [r for r in exact_cmp.splitlines() if r.startswith(needle)]
                fields = line.split("\t")
                fields[8] = "1"  # invert the replica's physical data input
                cmp.write_text(exact_cmp.replace(line, "\t".join(fields), 1))
                with self.subTest(inverted_copy=source), self.assertRaisesRegex(ValueError, "different physical inputs"):
                    w.inspect(root)

            graph.write_text(cloned_graph)
            cmp.write_text(cloned_cmp)

            live = root / "fitted"
            native = live / "combined/hps/project" / w.NATIVE_DRC
            native.parent.mkdir(parents=True)
            native.write_text(drc([w.BUS, "-1", "8.779", "144", ""]))
            copied = root / "copy"
            shutil.copytree(live, copied)
            tool = root / "fake-tool"
            tool.write_text("test-only, never executed")
            output = root / "readout"

            def bindings(directory):
                return {"fixture": w.sha(directory / "combined/hps/project" / w.NATIVE_DRC)}

            def fake_query(argv, **kwargs):
                reports = Path(argv[-1])
                reports.mkdir()
                for name in w.REPORTS:
                    shutil.copyfile(root / name, reports / name)

            with patch.object(w.subprocess, "run", side_effect=fake_query) as mocked:
                bad_copy = root / "bad-copy"
                shutil.copytree(copied, bad_copy)
                (bad_copy / "combined/hps/project" / w.NATIVE_DRC).write_text("wrong database binding")
                with self.assertRaisesRegex(ValueError, "copy differs"):
                    w.collect(live, bad_copy, root / "rejected", tool, bindings)
                mocked.assert_not_called()
                w.collect(live, copied, output, tool, bindings)
                mocked.assert_called_once()
            self.assertEqual(w.verify(live, copied, output, tool, bindings)["timing_rows"], 2304)

            report = output / "reports" / "paths.tsv"
            original = report.read_bytes()
            report.write_bytes(original.replace(b"0.104", b"0.105", 1))
            with self.assertRaisesRegex(ValueError, "receipt differs"):
                w.verify(live, copied, output, tool, bindings)
            report.unlink()
            with self.assertRaisesRegex(ValueError, "evidence inventory"):
                w.verify(live, copied, output, tool, bindings)
