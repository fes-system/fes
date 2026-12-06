#!/usr/bin/env python3
"""Phase A only (fes.persistence.words + RTC + ATA relaunch) from #2405s runner, against the holds private host."""
import argparse, importlib.util, json, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location("kitacc2405", "/data/de25-pc386-reseal/kitacc2405.py")
ka = importlib.util.module_from_spec(spec); spec.loader.exec_module(ka)
ap = argparse.ArgumentParser()
for a in ("--api", "--fogcast", "--video", "--kssh"): ap.add_argument(a, required=True)
ap.add_argument("--package", type=Path, required=True)
ap.add_argument("--out", type=Path, required=True)
args = ap.parse_args()
(args.out / "frames").mkdir(parents=True, exist_ok=True)
(args.out / "out").mkdir(parents=True, exist_ok=True)
ctl = ka.HostCtl(args.api, args.fogcast, args.kssh, args.video, args.out)
inst = ctl.cli("core-install", str(args.package), timeout=300)
pkg_id = inst.get("package_id") or args.package.stem
assert pkg_id == args.package.stem, pkg_id
p, rec = ka.drives.resolve("pmode")
disk_ids = {"pmode": ctl.install_disk(p) or rec["sha256"]}
res = {"package_id": pkg_id, "started_utc": ka.now_iso()}
res["phase_a_persistence"] = ka.run_phase_a(ctl, pkg_id, p, rec["sha256"], disk_ids)
res["finished_utc"] = ka.now_iso(); res["verdict"] = "PASS"
(args.out / "out" / "phase-a-results.json").write_text(json.dumps(res, indent=2) + "\n")
ka.log("PHASE A PASSED")
