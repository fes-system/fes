#!/usr/bin/env python3
"""DE10 fes.pc386: the seal's own Yosys elaboration of pc386_system, alone.
No Quartus, no fit, no seal. Run from <tree>/sources/misteross."""
import hashlib, json, sys
from pathlib import Path
root = Path.cwd().resolve(); sys.path.insert(0, str(root))
from scripts import pc386_quartus as producer, yosys_netlist
cache = Path(sys.argv[1])
yosys = yosys_netlist.authenticate(root, cache_root=cache, gpu_router="CUDA", lock=producer.LOCK)
producer.check_rom(root)
output = root / "build/claude-kbevents-pc386-elaborate"; project = output / "project"
project.mkdir(parents=True, exist_ok=True)
producer.elaborate_machine(root, output, project, yosys.path)
netlist = project / producer.MACHINE_NETLIST
print(json.dumps({"netlist": str(netlist), "bytes": netlist.stat().st_size,
                  "sha256": hashlib.sha256(netlist.read_bytes()).hexdigest(), "yosys": yosys.identity}, indent=1))
