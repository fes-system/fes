"""Opt-in Dreamcast shell variant: qsys_top's interconnects add no pipeline stages.

The GHRD's qsys_top carries `qsys_mm.maxAdditionalLatency` 4 on both of its
interconnect domains, the F2SDRAM scanout read path (`mm_interconnect_0`) and
the lightweight HPS bridge (`mm_interconnect_1`). Platform Designer spends that
allowance on agent, limiter and mux Avalon-ST pipeline stages. This variant
sets it to 0, as the window profile does in `machine/board.py`.

Deano scoped that setting to the window profile on 22 Nov 2026
(docs/validation/2026-11-22-de25-window-latency/method.md), so this is a
separately named measurement variant. It cannot be sealed or packaged: the
fitted wet reviews were authored against the latency-4 shell.
"""

from hashlib import sha256
import re

from boards.de25nano.scanout.shared_resets import checked_file


KEY = "dreamcast_shell_latency"
POLICY = "qsys-top-max-additional-latency-0-v1"
MAX_ADDITIONAL_LATENCY = 0
PARAMETER = "qsys_mm.maxAdditionalLatency"
TCL = f"set_domain_assignment {{$system}} {PARAMETER} {MAX_ADDITIONAL_LATENCY}\n"
TOP = "qsys_top/synth/qsys_top.v"
INTERCONNECTS = ("mm_interconnect_0", "mm_interconnect_1")
F2SDRAM_AGENT = "subsys_hps_f2sdram_adapter_axi4_sub_agent"
STAGE = r"altera_avalon_st_pipeline_stage_\w+"
# The four generated sources that fix the HPS read-response queue, as
# managed.HPS_READ_FIFO_SOURCE_HASHES pins them for the latency-4 shell.
# Platform Designer names a generated module after its parameters, so the
# latency-0 names are not known until the first generation. That generation
# stops in managed.hps_read_fifo_storage and prints the table to record here.
# Recorded from the first latency-0 generation (Quartus Pro 26.3 build 114).
# The wrapper, the AXI slave interface and the FIFO are byte-identical to the
# latency-4 sources that managed.HPS_READ_FIFO_SOURCE_HASHES pins. Only the
# interconnect is regenerated: it has no pipeline stage and binds the same
# interface module.
HPS_READ_FIFO_SOURCE_HASHES = {
    "qsys_top/altera_merlin_axi_slave_ni_19135/synth/qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_tk4g2fi.v":
        "7110bef3c734a17f5e3e7fadd79b03f71eb66a50f9793aee295389b602633818",
    "qsys_top/altera_merlin_axi_slave_ni_19135/synth/qsys_top_altera_merlin_axi_slave_ni_19135_s2jsurq.sv":
        "a083fd14d1933b7bc38c51b29d0a491a87430e0bfb1a5670d81ad5d9dd20edb7",
    "qsys_top/altera_mm_interconnect_1920/synth/qsys_top_altera_mm_interconnect_1920_au52jxq.v":
        "3482d9e660db1cbed5132bf735ce20d85ca1cbdf1c5800d11836d8fe5e1777d0",
    "qsys_top/altera_avalon_sc_fifo_1932/synth/qsys_top_altera_avalon_sc_fifo_1932_22gxxgi.v":
        "c564a429fc05dd521d9000ba7c696247266d952ab33103849f7e95dbc38b9881",
}


def selected(receipt):
    """Whether a staged project's Dreamcast receipt selects this variant."""
    value = receipt.get(KEY)
    if value not in (None, POLICY):
        raise ValueError("unknown Dreamcast shell latency selection")
    return value is not None


def stage(script, anchor):
    """Add the assignment while qsys_top is the loaded system, directly before it is saved."""
    if script.count(anchor) != 1 or not anchor.startswith("save_system ") or PARAMETER in script:
        raise ValueError("Dreamcast shell latency integration anchor differs")
    return script.replace(anchor, TCL + anchor)


def verify_staged(script, *, chosen):
    """The integration names the setting exactly once when selected, and never otherwise."""
    lines = script.splitlines(keepends=True)
    found = [index for index, line in enumerate(lines) if PARAMETER in line]
    if not chosen:
        if found:
            raise ValueError("unexpected Dreamcast shell latency assignment")
        return
    if (len(found) != 1 or lines[found[0]] != TCL or found[0] + 1 >= len(lines) or
            not lines[found[0] + 1].startswith("save_system ") or
            sum(line.startswith("save_system ") for line in lines[found[0]:]) != 1):
        raise ValueError("Dreamcast shell latency assignment differs")


def latency_values(project):
    return re.findall(r'altera:parameter_name="qsys_mm\.maxAdditionalLatency" altera:parameter_value="([^"]*)"',
                      checked_file(project, "qsys_top.qsys").read_text())


def instance_module(text, instance):
    """The generated qsys_top module bound to one named instance."""
    name = re.escape(instance)
    modules = re.findall(rf"^\s*(qsys_top_\w+)\s+{name}\s*\($", text, re.M)
    for end in re.finditer(rf"^\s*\)\s*{name}\s*\($", text, re.M):
        heads = re.findall(r"^\s*(qsys_top_\w+)\s*#\($", text[:end.start()], re.M)
        if not heads:
            raise ValueError("generated instance has no module: " + instance)
        modules.append(heads[-1])
    if len(modules) != 1:
        raise ValueError("generated instance not found exactly once: " + instance)
    return modules[0]


def module_source(project, module):
    """The one generated qsys_top source file that defines a module."""
    paths = [path for path in sorted((project / "qsys_top").glob(f"*/synth/{module}.*"))
             if path.suffix in (".v", ".sv")]
    if len(paths) != 1:
        raise ValueError("generated module source not found exactly once: " + module)
    name = paths[0].relative_to(project).as_posix()
    source = checked_file(project, name)
    if not re.search(rf"^\s*module\s+{re.escape(module)}\b", source.read_text(errors="replace"), re.M):
        raise ValueError("generated source does not define its module: " + name)
    return name


def verify_generated(project):
    """Every qsys_top connection carries 0, and neither generated interconnect has a pipeline stage.

    Only the two interconnects are searched. The AXI slave network interface
    and the burst adapter keep pipeline stages of their own at latency 0.
    """
    values = latency_values(project)
    if not values or set(values) != {str(MAX_ADDITIONAL_LATENCY)}:
        raise ValueError("Dreamcast qsys_top interconnect latency differs: " + repr(sorted(set(values))))
    top = checked_file(project, TOP).read_text()
    present = sorted(set(re.findall(r"^\s*(?:\)|qsys_top_\w+)\s+(mm_interconnect_\w+)\s*\($", top, re.M)))
    if present != list(INTERCONNECTS):
        raise ValueError("Dreamcast qsys_top interconnect set differs: " + repr(present))
    interconnects = {}
    for instance in INTERCONNECTS:
        name = module_source(project, instance_module(top, instance))
        data = checked_file(project, name).read_bytes()
        stages = len(re.findall(STAGE, data.decode(errors="replace")))
        if stages:
            raise ValueError(f"generated {instance} has {stages} pipeline stage references: {name}")
        interconnects[instance] = {"path": name, "sha256": sha256(data).hexdigest(), "pipeline_stages": 0}
    if F2SDRAM_AGENT not in checked_file(project, interconnects[INTERCONNECTS[0]]["path"]).read_text(errors="replace"):
        raise ValueError("generated mm_interconnect_0 is not the F2SDRAM interconnect")
    return {"policy": POLICY, "max_additional_latency": MAX_ADDITIONAL_LATENCY, "connections": len(values),
            "interconnects": interconnects}


def read_fifo_sources(project):
    """The read-response FIFO wrapper, then its generated parents and its FIFO, by instance.

    qsys_top binds mm_interconnect_0, which binds the F2SDRAM AXI slave network
    interface, whose read_rsp_fifo is the wrapper around the single-clock FIFO.
    A glob cannot choose the wrapper: the interface has a write queue wrapper too.
    """
    names = []
    text = checked_file(project, TOP).read_text()
    for instance in (INTERCONNECTS[0], F2SDRAM_AGENT, "read_rsp_fifo", "my_altera_avalon_sc_fifo_rd"):
        if instance == "read_rsp_fifo" and instance_module(text, instance) == instance_module(text, "write_rsp_fifo"):
            # The recipe changes the wrapper's storage. A shared wrapper would move the write queue too.
            raise ValueError("generated AXI slave interface shares one FIFO wrapper between its read and "
                             "write queues; re-derive the read-response storage recipe: " + names[-1])
        names.append(module_source(project, instance_module(text, instance)))
        text = checked_file(project, names[-1]).read_text(errors="replace")
    interconnect, interface, wrapper, fifo = names
    return wrapper, (interface, interconnect, fifo)


def read_fifo_pins(project, wrapper_original):
    """The variant's read-response FIFO wrapper and its recorded source pins.

    `wrapper_original` is the wrapper as generated, before its storage changes.
    """
    wrapper, parents = read_fifo_sources(project)
    actual = {wrapper: sha256(wrapper_original(wrapper)).hexdigest(),
              **{name: sha256(checked_file(project, name).read_bytes()).hexdigest() for name in parents}}
    if actual != HPS_READ_FIFO_SOURCE_HASHES:
        table = "".join(f'    "{name}":\n        "{digest}",\n' for name, digest in actual.items())
        raise ValueError(
            "Dreamcast latency-0 HPS read FIFO generated sources are not the recorded ones. "
            "Review these files, then record them as HPS_READ_FIFO_SOURCE_HASHES in "
            "boards/de25nano/dreamcast/shell_latency.py (recorded now: "
            f"{HPS_READ_FIFO_SOURCE_HASHES!r}):\nHPS_READ_FIFO_SOURCE_HASHES = {{\n{table}}}")
    return wrapper, dict(actual)
