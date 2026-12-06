#!/usr/bin/env python3
"""Cell-type counts and LUT-mask multiset digest of a Yosys JSON netlist: a
name-independent summary, for telling renamed logic from changed logic."""
import collections, hashlib, json, sys
for path in sys.argv[1:]:
    data = json.load(open(path))
    counts = collections.Counter(); masks = collections.Counter(); nets = 0
    for module in data["modules"].values():
        nets += len(module.get("netnames", {}))
        for cell in module.get("cells", {}).values():
            counts[cell["type"]] += 1
            for key in ("LUT", "INIT", "lut_mask"):
                if key in cell.get("parameters", {}):
                    masks[(cell["type"], key, cell["parameters"][key])] += 1
    summary = json.dumps([sorted(counts.items()), sorted(masks.items())]).encode()
    print(hashlib.sha256(summary).hexdigest()[:16], sum(counts.values()), "cells", nets, "nets", path)
