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
            self.assertEqual(w.inspect(root)["timing_rows"],2304)
            for name,old,new in (
                ("register-cones.tsv","|controls[0][0]","|controls[1][0]"),
                ("register-cones.tsv","|data[0]","|data[1]"),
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
