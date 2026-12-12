# SPDX-License-Identifier: MIT
"""Schedule one guest edge as a bounded, single-issue fabric pipeline."""

from functools import cache
import json
from pathlib import Path
import subprocess

STAGES = 7  # pc286_pipeline.sv commits seven edges after sampling.


def schedule(module):
    """Cut the mapped LUT graph, holding architectural state until commit.

    Only one snapshot is in flight. Its inputs and old state stay fixed
    throughout evaluation, so a short path need not be padded to the same
    length as a long one. A path crossing k cuts settles by edge k+1.
    """
    cells, ports, nets = (module[key] for key in ("cells", "ports", "netnames"))
    clock = ports["clk"]["bits"]
    lut, state = {}, []
    signals = [v["bits"] for v in (*ports.values(), *nets.values())]
    for cell in cells.values():
        pins = cell["connections"]
        signals.extend(pins.values())
        if cell["type"] == "$lut":
            lut[pins["Y"][0]] = pins["A"]
        elif cell["type"] == "$_DFF_P_" and pins["C"] == clock:
            state.append(cell)
        else:
            raise ValueError(f"expected only LUTs and rising-edge state on clk, got {cell['type']}")
    if not state or not lut or "commit" in nets or "commit" in ports:
        raise ValueError("expected an unscheduled CPU")

    @cache
    def depth(bit):
        return 1 + max(map(depth, lut[bit])) if bit in lut else 0

    longest = max(map(depth, lut))
    width = (longest + STAGES - 1) // STAGES
    # Pins must reflect committed state directly, including HLDA eligibility.
    # An output fed by a cut could show stale data on the next BCLK.
    for name, port in ports.items():
        if port["direction"] == "output" and max(map(depth, port["bits"])) > width:
            raise ValueError(f"pipeline would delay output {name}")

    commit = 1 + max(bit for bits in signals for bit in bits if isinstance(bit, int))
    ports["commit"] = {"direction": "input", "bits": [commit]}
    nets["commit"] = {"hide_name": 0, "attributes": {}, "bits": [commit]}
    for cell in state:
        cell["type"] = "$_DFFE_PP_"
        cell["port_directions"]["E"] = "input"
        cell["connections"]["E"] = [commit]

    # Assign all levels before changing any LUT inputs. Each edge can
    # cross at most six boundaries. Share a cut across its consumers.
    stage = {bit: (depth(bit) - 1) // width for bit in lut}
    cuts = {}
    for out, inputs in lut.items():
        for i, bit in enumerate(inputs):
            if bit in stage and stage[bit] < stage[out]:
                inputs[i] = cuts.setdefault(bit, commit + 1 + len(cuts))
    for bit, q in cuts.items():
        name = f"pc286_cut_{q}"
        if name in cells:
            raise ValueError(f"duplicate register {name}")
        cells[name] = {
            "hide_name": 0, "type": "$_DFF_P_", "attributes": {}, "parameters": {},
            "port_directions": {"C": "input", "D": "input", "Q": "output"},
            "connections": {"C": clock, "D": [bit], "Q": [q]},
        }
    print(f"286 transition: {longest} LUT levels, {width} per stage, "
          f"{len(state)} state bits, {len(cuts)} pipeline registers", flush=True)


def build(yosys: str, root: Path, project: Path, sources: tuple[str, ...]) -> None:
    def run(script):
        subprocess.run([yosys, "-Q", "-p", script], cwd=root, check=True, timeout=600)

    mapped = project / "mapped.json"
    step = project / "step.json"
    run(f"read_slang --single-unit --threads 2 --top pc286_step {' '.join(sources)}; "
        "hierarchy -check -top pc286_step; proc; flatten; opt; memory_map; techmap t:$bwmux; "
        "opt -purge -full; check -assert; scc -expect 0; dffunmap; opt_clean; "
        "techmap; simplemap; opt -fast -noff; abc9 -lut 5; clean; "
        f'write_json "{mapped}"')
    cpu = json.loads(mapped.read_text())["modules"]["pc286_step"]
    schedule(cpu)
    step.write_text(json.dumps({"modules": {"pc286_step": cpu}}))
    run(f'read_json "{step}"; hierarchy -check -top pc286_step; opt_clean -purge; check -assert; scc -expect 0; '
        "attrmap -remove src; attrmap -remove hdlname; rename -unescape; "
        f'write_verilog -noattr "{project}/pc286_step.v"')
