"""Asset-free strict fitted PVR reset report checks."""
import hashlib
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from boards.de25nano.dreamcast import wet_pvr_reset as p


class WetPvrReset(unittest.TestCase):
    def fixture(self):
        rows = [("clock",p.BUS,"10.000","0.000 5.000")]
        loads = {}
        for n in sorted(p.NODES):
            target = n.replace("pvr_display|soft_reset[1]","renderer.frame|raster_done")
            digest = hashlib.sha256((target+"\n").encode()).hexdigest()
            loads[n] = (1,digest)
            rows.extend([("cell",n,"tennm_ff_hipi"),("root",n,"clk",p.CLOCK),
                         ("from",n,p.CLOCK),("to",n,target),("async",n,"408","0")])
            for source in sorted(p.ROOTS):
                rows.extend([("root",n,"d",source),("from",n,source)])
        for c in sorted(p.CORNERS):
            for n in sorted(p.NODES):
                target = n.replace("pvr_display|soft_reset[1]","renderer.frame|raster_done")
                for k in ("setup","hold"):
                    for role,s,t in (("from",n,target),("to",p.DATA,n),("data",p.DATA,n)):
                        rows.append(("path",c,role,n,k,s,t,p.BUS,p.BUS,"0.234",
                                     f"{s};{s}|q;{t}|d;{t}"))
        return "".join("\t".join(r)+"\n" for r in rows),loads

    def test_exact_native_shape_and_mutations(self):
        text,loads = self.fixture()
        with TemporaryDirectory() as work:
            f = Path(work)/"proof.tsv"
            f.write_text(text)
            self.assertEqual(p.inspect(f,loads)["timing_rows"],48)
            for old,new in (("\t408\t0","\t408\t1"),("\t408\t0","\t0\t0"),
                            ("\td\t"+p.DATA,"\tena\t"+p.DATA),
                            (";"+p.REPLICA+"|d",";"+p.REPLICA+"|clrn"),
                            ("10.000","5.000"),("0.234","-0.234"),
                            ("\t"+p.BUS+"\t"+p.BUS+"\t","\t"+p.BUS+"\tforeign\t"),
                            ("\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|raster_done","\t"+p.BASE+"\tother_register")):
                with self.subTest(old=old):
                    self.assertIn(old,text)
                    f.write_text(text.replace(old,new,1))
                    with self.assertRaises(ValueError):
                        p.inspect(f,loads)
            f.write_text("".join(text.splitlines(keepends=True)[:-1]))
            with self.assertRaisesRegex(ValueError,"missing corner"):
                p.inspect(f,loads)
