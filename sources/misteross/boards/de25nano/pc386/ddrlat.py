"""DIAGNOSTIC ONLY: the DE25 pc386 486SX with the DDR port 0 latency probe for a CPU.

build_pc386_package.py --diagnostic ddrlat applies this to the pc386 board
spec it has just loaded. The spec's own files are untouched, so a build
without the switch stages what it always staged; with it the derived
pc386_system names pc386_ddrlat_cpu where it named fes_i386_cpu, the probe's
source joins the captured set and the Yosys elaboration, and the record says
diagnostic = ddrlat, which moves its BUILD_ID. Nothing else of the machine,
its clocks, its Qsys system or its gates changes.
"""
from __future__ import annotations

import hashlib

NAME = "ddrlat"
MODEL = "486sx"
RTL = "cores/fes-pc386/rtl/pc386_ddrlat_cpu.sv"
PATCH = "pc386/ddrlat.py"
CPU_BEFORE = b"    fes_i386_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"
CPU_AFTER = b"    pc386_ddrlat_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"
DESCRIPTION = ("DIAGNOSTIC, not a computer: the standard DE25 pc386 486SX machine with pc386_ddrlat_cpu in the "
               "CPU's place. It reads HPS DDR port 0, bins the read latency in machine clocks and writes the "
               "bins to the ATA disk. Development only.")


def retarget_cpu(system):
    """The derived pc386_system with the probe where the CPU was, and the change's record."""
    if system.count(CPU_BEFORE) != 1:
        raise ValueError("DE25 ddrlat system anchor changed: " + CPU_BEFORE.decode())
    result = system.replace(CPU_BEFORE, CPU_AFTER)
    return result, {"before_sha256": hashlib.sha256(system).hexdigest(),
                    "after_sha256": hashlib.sha256(result).hexdigest(),
                    "changes": [{"before": CPU_BEFORE.decode(), "after": CPU_AFTER.decode(), "count": 1}]}


def apply(spec):
    """Make a freshly loaded pc386 board spec the diagnostic's. Returns it."""
    if getattr(spec, "DIAGNOSTIC", None) is not None:
        raise ValueError("the pc386 spec already has a diagnostic")
    rtl, patch = spec.MISTEROSS + RTL, spec.BOARD + PATCH
    spec.DIAGNOSTIC = NAME
    spec.MODELS = {MODEL: spec.MODELS[MODEL]}
    spec.SOURCES = spec.SOURCES | {rtl, patch}
    elaboration, record_parameters = spec.elaboration, spec.record_parameters

    def diagnostic_elaboration(sources, model=None):
        files, cpu, derived = elaboration(sources, model)
        if cpu is not None or spec.selected(model) != MODEL:
            raise ValueError("the ddrlat diagnostic is the 486SX's alone")
        files["pc386_system.sv"], derived["pc386_system_ddrlat_cpu"] = retarget_cpu(files["pc386_system.sv"])
        files["pc386_ddrlat_cpu.sv"] = sources[rtl]
        return files, cpu, derived

    def diagnostic_record_parameters(root, model=None):
        return {**record_parameters(root, model), "diagnostic": NAME}

    spec.elaboration, spec.record_parameters = diagnostic_elaboration, diagnostic_record_parameters
    return spec
