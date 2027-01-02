"""Verify the clock of every fitted IA-32 register and placement advisory."""
from collections import Counter
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

from boards.de25nano.scanout import async_inputs, machine_findings as mf
from scripts.quartus_tools import held_quartus_lease

HERE = Path(__file__).resolve().parent
TCL = HERE / "guest_clocks.tcl"
BASE = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
GUEST = BASE + "guest|"
CPU = BASE + "ram_pll|fes_tmu_pll_outclk2 8.000"
CARD = "fes_machine_pll|machine_pll_outclk0 15.957"
PROJECT = Path("combined/hps/project")
DRC = PROJECT / "output_files/golden_top.tq.drc.signoff.rpt"

# Only the asynchronous FIFO and the request/reply link use both clocks.
# The memory primitive has register nodes on both ports.
DOMAINS = {
    CPU: {"link|active_sync", "link|answer_sync", "link|done", "link|payload", "link|result",
          "link|tag", "link|waiting", "fifo|wgray", "fifo|wr", "fifo|rd_meta", "fifo|rd_sync"},
    CARD: {"link|active", "link|answer", "link|command", "link|pending", "link|quiet",
           "link|received", "link|received_swaps",
           "link|reply", "link|return_sync", "link|tag_sync", "fifo|rd", "fifo|rgray",
           "fifo|valid", "fifo|wr_meta", "fifo|wr_sync"},
}


def verify(lines, rows):
    """Names are the raw get_node_info names, including fitted copy suffixes."""
    nodes = {}
    counts = Counter()
    observed = set()
    for line in lines:
        fields = line.split("\t")
        mf.require(len(fields) == 3 and fields[1] == "1" and fields[2] in DOMAINS,
                   "missing, multiple or unexpected guest register clock: " + line)
        name, _, clock = fields
        mf.require(name.startswith(GUEST) and name not in nodes, "invalid or repeated guest node: " + name)
        nodes[name] = clock
        path = name[len(GUEST):]
        group = path.partition("|")[0] if "|" in path else "host"
        if group in ("host", "processor"):
            mf.require(path and clock == CPU, "guest register outside cpu_clk: " + name)
        elif path.startswith("fifo|ram_rtl_0|auto_generated|altera_syncram_impl1|"):
            observed.add(("ram", clock))
        else:
            signal = re.split(r"[\[~]", path, maxsplit=1)[0]
            mf.require(signal in DOMAINS[clock], "unexpected guest interface clock: " + name)
            observed.add((signal, clock))
        counts[group + ("_cpu" if clock == CPU else "_card")] += 1
    expected = {(name, clock) for clock, names in DOMAINS.items() for name in names | {"ram"}}
    mf.require(observed == expected and counts["processor_cpu"] and counts["host_cpu"],
               "incomplete fitted guest clock inventory")
    subjects = [row[0] for row in rows if row[0].startswith(GUEST)]
    mf.require(subjects and len(set(subjects)) == len(subjects), "missing or repeated guest placement rows")
    for name in subjects:
        mf.require(nodes.get(name) == CPU, "guest TMC-20602 register missing from cpu_clk: " + name)
    return {"registers": dict(counts), "guest_placement_rows": len(subjects)}


def collect(directory, quartus_sta):
    """TimeQuest updates caches on open. Query a private copy of this exact fit."""
    mf.require(held_quartus_lease("pro") is not None, "guest clock query requires a Quartus Pro lease")
    directory = Path(directory).resolve()
    tool = Path(quartus_sta).resolve(strict=True)
    tool_sha = async_inputs.sha(tool)
    before = async_inputs.bindings(directory)
    inputs = directory.parent / "build-inputs.json"
    sources = json.loads(inputs.read_bytes())["source_inputs"]
    for source in (Path(__file__).resolve(), TCL):
        key = source.relative_to(HERE.parents[2]).as_posix()
        mf.require(sources.get(key) == async_inputs.sha(source), "unbound guest clock reviewer: " + key)
    _, rows = mf.table((directory / DRC).read_text(), "TMC-20602")
    log = directory / "guest-clocks.log"
    report = directory / "guest-clocks.tsv"
    with tempfile.TemporaryDirectory(prefix="fes-sst1-clocks-") as work:
        root = Path(work)
        (root / "OWNER").write_text("owner: FES / DE25 Voodoo\npurpose: Fitted register clocks\n"
                                    "when: TimeQuest exits\n")
        copied = root / "fit"
        shutil.copytree(directory / "combined", copied / "combined")
        shutil.copyfile(inputs, root / inputs.name)
        mf.require(async_inputs.bindings(copied) == before, "guest clock query copied a different fit")
        project = copied / PROJECT
        with log.open("xb") as stream:
            subprocess.run([str(tool), "-t", str(TCL)], cwd=project, stdout=stream, stderr=subprocess.STDOUT,
                           check=True, timeout=240)
        shutil.copyfile(project.parent / "registers.tsv", report)
    mf.require(async_inputs.bindings(directory) == before and async_inputs.sha(tool) == tool_sha,
               "original fit or TimeQuest changed during guest clock review")
    lines = report.read_text().splitlines()
    result = verify(lines, rows)
    mf.require(re.findall(r"^Registers: (\d+)$", log.read_text(errors="replace"), re.M) == [str(len(lines))],
               "incomplete guest register clock report")
    result.update(bindings=before, tool_sha256=tool_sha, registers_sha256=async_inputs.sha(report))
    (directory / "guest-clocks.json").write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
    print(f"Verified {len(lines)} guest clocks and {result['guest_placement_rows']} placement rows", flush=True)
