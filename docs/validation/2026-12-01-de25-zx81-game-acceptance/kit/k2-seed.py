#!/usr/bin/env python3
"""k2-seed.py HOLD: seed HOLD/cases.json with the picture crops measured from claim K1 calibration grabs
(3x integer scale of the 256x192 picture: x 577; y 214 NTSC, 285 PAL), so cases.py skips its calibration."""
import json, sys
from pathlib import Path
p = Path(sys.argv[1]) / "cases.json"
s = json.loads(p.read_text()) if p.exists() else {"entries": {}, "crop": {}, "runs": {}}
s["crop"].update({"zx81": [768, 576, 577, 285], "ts1000": [768, 576, 577, 214], "ts1500": [768, 576, 577, 214]})
p.write_text(json.dumps(s, indent=1))
print(json.dumps(s["crop"]))
