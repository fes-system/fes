"""The DE25's i486DX CPU (#2135, plan docs/validation/2026-11-22-i486dx-core-plan).

The DX is fes_i386_cpu with the 387 on and the 486 identity. It uses
an 8 KiB two-way L1I, the shared 16 KiB four-way L1D, load forwarding,
and 32-bit scaled-index late forwarding. It is DE25 only. Nothing here is read by a DE10 build: the DE10's
CPU closure is scripts/yosys_netlist.py's CPU_SOURCES, and this tree is
outside it, so the DE10 netlist and BUILD_ID do not move (the plan's "Fork
and sync").

Two kinds of difference from the integer core, as the plan sets out:
- **Forked** instruction cache and x87 wrapper. FORKS pins their upstream
  bytes so an upstream change requires checking each fork.
- **Derived**: fes_i486dx_cpu is fes_i386_cpu with anchored edits:
  the module renamed so no tool sees two fes_i386_cpu modules, and the L1I,
  x87, dfwd, and agu instances retargeted to their forks (with late_scale
  wired from dfwd to agu). An anchor that moves fails the build.

The decoder, microcode and x87 arithmetic backend are shared verbatim.
The 387 and the 486 identity are pc386_system's own top parameters
(X87_PRESENT, I486), set by the DE25 producer (../build.py).
"""
from pathlib import Path
import hashlib

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]  # sources/misteross
BOARD = "boards/de25nano/pc386/i486dx/"
I386 = "cores/fes-common/rtl/i386/"
TOP = "fes_i486dx_cpu"
UPSTREAM_TOP = "fes_i386_cpu"
CPU_UPSTREAM = I386 + "fes_i386_cpu.sv"
CPU_FILE = TOP + ".sv"
QUEUE_DEPTH = 4

# Each fork records its upstream path and the upstream bytes at the fork point.
FORKS = {
    I386 + "fes_i386_l1i.sv": (BOARD + "fes_i486dx_l1i.sv",
                               "b82ff2f84f0dd8ea2a35b084e3a900e899114480c49ded5516181a1e19307957"),
    I386 + "fes_i386_x87.sv": (BOARD + "fes_i486dx_x87.sv",
                              "c9b17cbd482eff442e32bf33b3e109151924109cba053e48599a6d99db2623ca"),
    I386 + "fes_x87_trans.sv": (BOARD + "fes_i486dx_x87_trans.sv",
                                "47b63e16fc7403b54cb1bddff15da04ff86381680fe5cb8c90918ae0e927089a"),
    I386 + "fes_x87_slow.sv": (BOARD + "fes_i486dx_x87_slow.sv",
                               "9a486e57ca167d8a81226f6327378e03e2b55916b381ceabca84d9981c9fed31"),
    I386 + "fes_i386_dfwd.sv": (BOARD + "fes_i486dx_dfwd.sv",
                                "5e9b4aeb5f9c72210b477bed8a3de05562f790949120e4f5626a2068170e5302"),
    I386 + "fes_i386_agu.sv": (BOARD + "fes_i486dx_agu.sv",
                               "790424c71234d13b52aca15dcf06c897c1df7868184047f9704497b620dfb236"),
}

HEADER_BEFORE = b"// SPDX-License-Identifier: MIT\n"
HEADER_AFTER = (b"// SPDX-License-Identifier: MIT\n"
                b"// GENERATED: fes_i486dx_cpu, the DE25's i486DX, is fes_i386_cpu with the edits\n"
                b"// boards/de25nano/pc386/i486dx/derive.py makes (two-way L1I, x87 queue,\n"
                b"// and scaled-index late forwarding). Edit fes_i386_cpu.sv or derive.py.\n")
RENAME = (b"module fes_i386_cpu #(", b"module fes_i486dx_cpu #(", 1)
# (before, after, count in the upstream file).
CPU_EDITS = (
    (HEADER_BEFORE, HEADER_AFTER, 1),
    RENAME,
    (b"    fes_i386_l1i l1i (\n", b"    fes_i486dx_l1i l1i (\n", 1),
    (b"    logic [1:0]  late, late_hi;\n", b"    logic [1:0]  late, late_hi, late_scale;\n", 1),
    (b"    fes_i386_dfwd dfwd (\n", b"    fes_i486dx_dfwd dfwd (\n", 1),
    (b".row, .last, .late, .late_hi, .stall(lea_stall),",
     b".row, .last, .late, .late_hi, .late_scale, .stall(lea_stall),", 1),
    (b"    logic [1:0]  ag_late, ag_late_hi;\n", b"    logic [1:0]  ag_late, ag_late_hi, ag_late_scale;\n", 1),
    (b"            ag_late <= late;\n            ag_late_hi <= late_hi;\n",
     b"            ag_late <= late;\n            ag_late_hi <= late_hi;\n            ag_late_scale <= late_scale;\n", 1),
    (b"            ag_late <= 2'd0;\n            ag_late_hi <= 2'd0;\n",
     b"            ag_late <= 2'd0;\n            ag_late_hi <= 2'd0;\n            ag_late_scale <= 2'd0;\n", 1),
    (b"    fes_i386_agu agu (\n", b"    fes_i486dx_agu agu (\n", 1),
    (b".row(ag_row), .last(ag_last), .disp(ag_disp), .late(ag_late), .late_hi(ag_late_hi),\n",
     b".row(ag_row), .last(ag_last), .disp(ag_disp), .late(ag_late), .late_hi(ag_late_hi), .late_scale(ag_late_scale),\n", 1),
)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def derive_cpu(source, *, rename=True, queue_depth=QUEUE_DEPTH):
    """fes_i486dx_cpu from fes_i386_cpu's bytes, and a record of the edits. With rename False, the
    benches' form: every edit but the module's name, so a bench that reads the CPU's hierarchy by
    fes_i386_cpu's name (lockstep_tb, machine_tb) runs the DX unchanged. The synthesis form is
    always renamed, since there the integer core's files are never read beside it."""
    if queue_depth not in (2, 4):
        raise ValueError(f"unsupported x87 queue depth: {queue_depth}")
    x87 = (b"    fes_i386_x87 x87 (\n",
           f"    fes_i486dx_x87 #(.QUEUE_DEPTH({queue_depth})) x87 (\n".encode(), 1)
    edits = [edit for edit in (*CPU_EDITS, x87) if rename or edit != RENAME]
    result = source
    for before, after, count in edits:
        if source.count(before) != count:
            raise ValueError("fes_i386_cpu changed under an i486DX derivation anchor: " + before[:60].decode())
        result = result.replace(before, after)
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "changes": [{"before": b.decode(), "after": a.decode(), "count": n} for b, a, n in edits]}


def check_forks(root=ROOT):
    """Each fork's upstream still has the bytes it was forked from."""
    stale = [upstream for upstream, (_, pinned) in FORKS.items() if sha((Path(root) / upstream).read_bytes()) != pinned]
    if stale:
        raise ValueError("i486DX forks behind their upstream (sync the fork, then its FORKS pin): " + ", ".join(stale))


def cpu_sources(cpu_sources, derived_cpu):
    """The DX's CPU sources in read order: cpu_sources (yosys_netlist.CPU_SOURCES,
    paths under sources/misteross) with each forked file and fes_i386_cpu replaced.
    derived_cpu is where fes_i486dx_cpu.sv was written."""
    swap = {upstream: fork for upstream, (fork, _) in FORKS.items()}
    swap[CPU_UPSTREAM] = str(derived_cpu)
    if not set(swap) <= set(cpu_sources):
        raise ValueError("the CPU source list no longer names every file the i486DX replaces")
    return tuple(swap.get(path, path) for path in cpu_sources)


def write_cpu(output, root=ROOT, *, rename=True, queue_depth=QUEUE_DEPTH):
    """Write fes_i486dx_cpu.sv into output; its path and the derivation's record."""
    check_forks(root)
    data, record = derive_cpu((Path(root) / CPU_UPSTREAM).read_bytes(), rename=rename, queue_depth=queue_depth)
    output = Path(output)
    output.mkdir(parents=True, exist_ok=True)
    # The file is named for its module, which the benches' lint requires (DECLFILENAME).
    path = output / (CPU_FILE if rename else UPSTREAM_TOP + ".sv")
    path.write_bytes(data)
    return path, record


def sim_sources(output, root=ROOT, *, rename=False, queue_depth=QUEUE_DEPTH):
    """For a bench: the DX's CPU sources as absolute paths, fes_i486dx_cpu.sv written into output, by
    default in the benches' form (derive_cpu rename False: the top keeps fes_i386_cpu's name)."""
    from scripts import yosys_netlist  # the caller has sources/misteross on its path
    cpu, _ = write_cpu(output, root, rename=rename, queue_depth=queue_depth)
    return tuple(Path(path) if Path(path).is_absolute() else Path(root) / path
                 for path in cpu_sources(yosys_netlist.CPU_SOURCES, cpu))
