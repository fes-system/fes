"""Verify three distinct managed launch bindings and summarize their evidence."""
import json
from pathlib import Path
import sys


def read(path):
    return json.loads(path.read_text())


def report(campaign):
    results = {}
    bindings = set()
    head = (campaign / "head").read_text().strip()
    for mode in ("normal-1", "normal-2", "loaded"):
        run = Path((campaign / (mode + ".run")).read_text().strip())
        result = read(run / "session/result.json")
        load = read(run / "session/host-load.json")
        audits = {k: read(run / (k + "-audit.json")) for k in ("first", "retry")}
        timelines = read(run / "queue-timelines.json")
        binding = result["goals"]["normal-game-launch"]["binding"]["id"]
        if (binding in bindings or load["enabled"] != (mode == "loaded")
                or not result["pass"] or (run / "final-exit-code").read_text().strip() != "0"
                or (run / "before.json").read_bytes() != (run / "after.json").read_bytes()
                or read(run / "software-receipt.json")["source_commit"] != head
                or set(timelines) != {"first", "stall", "retry"}):
            raise ValueError(f"{mode}: campaign identity, load, or restore mismatch")
        bindings.add(binding)
        results[mode] = {"run": str(run), "capture": audits["first"], "retry": audits["retry"],
                         "stall": result["goals"]["stall"], "host_load": load,
                         "queue_peak": max(b[0] for b in timelines["first"]["bins"])}
    return {"source_commit": head, "pass": True, "runs": results}


if __name__ == "__main__":
    print(json.dumps(report(Path(sys.argv[1])), indent=2, sort_keys=True))
