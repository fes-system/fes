#!/usr/bin/env python3
"""Collect one Kit D25 claim's facts for the ZX81-family reseal record (one JSON to stdout).

    zx81fam-collect.py RUN   (RUN is a claim directory under /data/de25-zx81fam, such as H3)
"""
import json, re, subprocess, sys
from pathlib import Path
R = Path("/data/de25-zx81fam"); H2 = R / sys.argv[1]
SEAL = R / "seal/hilq/builds/baseline-zx81fam-hdmi-ca42c480"
BUILD = SEAL / "wt-seal/sources/misteross/build/hilq-de25"
def ymax(p):
    r = subprocess.run(["ffmpeg", "-v", "error", "-xerror", "-i", str(p), "-vf",
        "signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=-", "-f", "null", "-"], capture_output=True, text=True)
    m = re.findall(r"YMAX=(\d+)", r.stdout)
    return int(m[0]) if r.returncode == 0 and m else None
def slacks(path):
    out = {}
    for typ, clk, slack in re.findall(r"Type  : (Setup|Hold) \x27([^\x27]+)\x27\nSlack : (-?[\d.]+)", path.read_text()):
        key = f"{typ} {clk}"; out[key] = min(out.get(key, 9e9), float(slack))
    return out
cores = {}
for line in (R / "B-hdmi/core-build.result").read_text().split("\n"):
    if not line.strip(): continue
    _, fcore, sha, slug = line.split()
    summ = json.loads((BUILD / slug / "build-summary.json").read_text())
    res = json.loads((H2 / "out" / slug / "result.json").read_text())
    conf = H2 / "out" / slug / "conformance/conformance.json"
    stills = sorted(p for p in (H2 / "out" / slug).rglob("*.png") if p.name != "live.png")
    y = {p.relative_to(H2 / "out").as_posix(): ymax(p) for p in stills}
    cores[summ["core_id"]] = {
        "slug": slug, "model": summ["model"], "package_id": Path(fcore).stem, "package_sha256": sha,
        "rbf_sha256": summ["rbf_sha256"], "build_id": summ["build_id"], "classification": summ["classification"],
        "package_timing_admission": summ["package_timing_admission"], "source_revision": summ["revision"],
        "result_core_id": res.get("core_id"), "verdict": res["verdict"],
        "checks": {k: ("PASS" if v["ok"] else "FAIL") for k, v in sorted(res["checks"].items())},
        "conformance_steps": (json.loads(conf.read_text()).get("verdict") if conf.is_file() else None),
        "conformance_pending": res.get("conformance_pending"),
        "slack": slacks(BUILD / slug / "signoff/combined/hps/project/output_files/golden_top.sta.summary"),
        "stills": len(y), "black": sorted(k for k, v in y.items() if v is not None and v <= 40),
        "unreadable": sorted(k for k, v in y.items() if v is None),
        "boot_frames_ymax": {k: v for k, v in y.items() if k.endswith(("10-core.png", "11-core.png"))},
    }
cand = json.loads((H2 / "out/candidate-active.json").read_text())
before = json.loads((H2 / "out/baseline-before.json").read_text())
after = json.loads((H2 / "out/baseline-after.json").read_text())
act = json.loads((H2 / "out/software-activate.json").read_text())
rest = json.loads((H2 / "out/software-restore.json").read_text())
status = Path("/home/deano/kit-status/de25-TRWU8J8G-STATUS.md").read_text()
claim = [l for l in status.splitlines() if f"evidence {H2};" in l or f"Evidence {H2}" in l]
print(json.dumps({"cores": cores,
    "kit": {"image_sha256": cand["agent_health"]["artifacts"]["image_sha256"],
            "boot_id_before": before.get("boot_id") or before["agent_health"].get("boot_id"),
            "boot_id_after": after.get("boot_id") or after["agent_health"].get("boot_id"),
            "agent_revision": cand["agent_health"]["artifacts"]["agent_revision"],
            "tested_bundle": act["pending"]["candidate"], "restored_bundle": rest["pending"]["candidate"],
            "runtime_sha256": (H2 / "out/runtime-active.sha256").read_text().split()[0],
            "restore": json.loads((H2 / "out/restore-verification.json").read_text())["passed"],
            "verdict": (H2 / "verdict").read_text().strip()},
    "claim_lines": claim}, indent=1))
