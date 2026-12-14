#!/usr/bin/env python3
"""Stage the executable lean P5 motherboard for a standalone DE25 diagnostic fit."""
import argparse
import json
from pathlib import Path
import re
import subprocess
import sys
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[2]))
from boards.de25nano.pcp5 import clocks, fit_shell as fit  # noqa: E402

pc = fit.pc
ROOT = pc.MISTEROSS + "cores/fes-pcp5/"
RTL = ROOT + "rtl/"
AT_FILES = (*fit.ENGINE, "pcp5_boot16.sv", "pcp5_system_exec.sv", "pcp5_at_memory.sv", "pcp5_at_cpu.sv")


def cpu_files(revision):
    """Match the board simulator's synthesizable RTL set at the selected Git revision."""
    tree = revision + ":" + RTL.rstrip("/")
    names = subprocess.check_output(["git", "ls-tree", "--full-tree", "--name-only", tree],
                                    cwd=fit.MODULE, text=True).splitlines()
    return ordered_cpu_files(names)


def ordered_cpu_files(names):
    """The CPU's SystemVerilog modules in the board's Qsys file order."""
    modules = {name for name in names if name.endswith(".sv")}
    if missing := set(AT_FILES) - modules:
        raise ValueError("missing CPU RTL: " + ", ".join(sorted(missing)))
    # Retain the original Qsys file order when replaying an older board.
    return (*AT_FILES, *sorted(modules - set(AT_FILES)))


def select_boot(read, cpu):
    """Read the P5 engine, its AT connection and the lean profile through read(path).

    The diagnostic reads a Git revision; the fes.pcp5 producer reads its captured
    source closure. Both stage the same files from the same bytes.
    """
    engine = {name: read(RTL + name) for name in cpu}
    core, fp_derivations = fit.native_fp_sources(engine, read)
    if "pcp5_page_map.sv" in cpu:
        for name in COMMON_I386:
            core[name] = read(pc.MISTEROSS + "cores/fes-common/rtl/i386/" + name)
    core.update(engine)
    adaptor = read(ADAPTOR)
    bus = read(RTL + "pcp5_at_bus.svh")
    connect = pc.board.module({ADAPTOR: adaptor}, ADAPTOR, "pcp5_selected_at_machine").connect
    lean_source = read(LEAN)
    lean_configure = pc.board.module({LEAN: lean_source}, LEAN, "pcp5_selected_lean_profile").configure
    return {"core": core, "fp_derivations": fp_derivations, "adaptor": adaptor, "bus": bus, "connect": connect,
            "lean_source": lean_source, "lean_configure": lean_configure}


ADAPTOR = ROOT + "at_machine.py"
LEAN = pc.BOARD + "pcp5/lean.py"
COMMON_I386 = ("fes_i386_pkg.sv", "fes_i386_tlb.sv")


def boot_netlist(sources, files, model, unused_cpu, *, connect, bus, core, lean_configure, elaborate, derivations,
                 mailboxes=None):
    if model != fit.MODEL or unused_cpu is None:
        raise ValueError("the executable diagnostic requires the DE25 AT motherboard")
    derive = pc.board.module(sources, pc.DERIVE, "pcp5_boot_board_derive")
    files = files.copy()
    del files[pc.DX_READ_CACHE]
    drop_presenter = "pc386_presenter.sv" not in files
    files["pc386_system.sv"], _ = derive.retarget_system(
        sources[pc.MISTEROSS + "cores/fes-pc386/rtl/pc386_system.sv"], drop_presenter=drop_presenter)
    files = lean_configure(files)
    files["pc386_system.sv"] = connect(files["pc386_system.sv"], bus)
    if mailboxes is not None:
        files = mailboxes.derive(files, core)
    derivations.update({name: fit.sha(data) for name, data in files.items()})

    # The motherboard frontend must see the same parameter and ports as the
    # native Quartus CPU. It elaborates only their connection, without a stub driver.
    name = b"module pcp5_at_cpu #("
    header, separator, _ = core["pcp5_at_cpu.sv"].partition(b"\n);")
    if header.count(name) != 1 or not separator:
        raise ValueError("P5 CPU declaration changed")
    files["pcp5_at_cpu_decl.sv"] = header.replace(name, b"(* blackbox *) " + name) + separator + b"\nendmodule\n"
    # The DX recipe requires a file for its legacy CPU source. Its unreferenced
    # declaration meets that requirement without synthesizing a legacy CPU.
    old_header, separator, _ = unused_cpu.partition(b"\n);\n")
    if b"module fes_i486dx_cpu #(" not in old_header or not separator:
        raise ValueError("legacy source declaration changed")
    netlist, evidence = elaborate(sources, files, model, old_header + separator + b"endmodule\n")
    if netlist.count(b"  pcp5_at_cpu ") != 1 or b"shell_stimulus" in netlist or b"cpu_fit_engine" in netlist:
        raise ValueError("expected one real P5 CPU connected to the AT fabric")
    if mailboxes is not None:
        mailboxes.check_netlist(netlist)
    return netlist, evidence


def add_core(files, derived, core, derivations, **classification):
    """Add the native P5 sources to the pc386 standard component and record the motherboard."""
    qsys = "fes_de25_pc386_standard_hw.tcl"
    for name, data in core.items():
        files[name] = data
        files[qsys] += f"\nadd_fileset_file {name} SYSTEM_VERILOG PATH {name}\n".encode()
    derived["pc386_system.v"].update(cpu="pcp5_at_cpu", x87="pcp5_fp", forks={}, **classification,
                                     boot_motherboard_sha256=derivations)
    return files, derived


def verify_staged_display_reply(output, name, source, derived):
    """Verify prepare wrote and recorded the exact private display derivative."""
    relative = "fes_mailbox/" + name
    expected = {"upstream_sha256": fit.sha(source), "sha256": fit.sha(derived)}
    hps = output / "combined/hps"
    if fit.sha((hps / "project" / relative).read_bytes()) != expected["sha256"]:
        raise ValueError("prepared board staged the wrong display reply RTL")
    for path in (hps / "inputs.json", output / "snapshot.json"):
        board = json.loads(path.read_bytes())[pc.board.RECORD]
        if (board["staged_source_sha256"].get(relative) != expected["sha256"]
                or board["derivations"].get(name) != expected):
            raise ValueError("prepared board recorded the wrong display reply RTL in " + path.name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--revision", required=True, help="commit containing the boot engine, board connection and adapter")
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--cache-root", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--seed", type=int, default=2)
    parser.add_argument("--replay", type=Path, help="reuse the embedded ID of an earlier boot diagnostic and verify its hardware")
    parser.add_argument("--clock", choices=clocks.PROFILES, help="machine PLL profile; defaults to the replay profile or bringup")
    args = parser.parse_args()
    replay = json.loads(args.replay.read_bytes()) if args.replay else None
    replay_profile = replay.get("clock_profile", "performance") if replay is not None else None
    profile = args.clock or replay_profile or clocks.DEFAULT_PROFILE
    if replay_profile and profile != replay_profile:
        parser.error("clock profile differs from the replay")
    with clocks.select(pc, profile):
        stage(args, profile, replay)


def stage(args, profile, replay):
    revision = subprocess.check_output(["git", "rev-parse", "--verify", args.revision + "^{commit}"],
                                       cwd=fit.MODULE, text=True).strip()
    if not re.fullmatch("[0-9a-f]{40}", revision):
        raise ValueError("expected a full revision")

    def read(path):
        return subprocess.check_output(["git", "show", revision + ":" + path], cwd=fit.MODULE)

    cpu = cpu_files(revision)
    selected = select_boot(read, cpu)
    core, fp_derivations, adaptor, bus = (selected[name] for name in ("core", "fp_derivations", "adaptor", "bus"))
    connect, lean_source, lean_configure = (selected[name] for name in ("connect", "lean_source", "lean_configure"))
    mailboxes = None
    display_reply = None
    # Older retained target100 measurements still replay their original fabric
    # bundles. New builds select the revision-bound video mailboxes at 101 MHz.
    if profile == "target100" and (replay is None or replay.get("video_mailboxes_sha256")):
        mailbox_root = pc.BOARD + "pcp5/"
        mailbox_path = mailbox_root + "video_mailboxes.py"
        mailbox_source = read(mailbox_path)
        mailboxes = pc.board.module({mailbox_path: mailbox_source}, mailbox_path, "pcp5_selected_video_mailboxes")
        core.update({name: read(mailbox_root + name) for name in mailboxes.RTL})
        if hasattr(mailboxes, "derive_display_reply") and (replay is None or replay.get("display_reply_sha256")):
            display_source = read(pc.board.COMMON + "rtl/" + mailboxes.DISPLAY_CDC)
            display_reply = mailboxes.derive_display_reply(display_source)
    derivations = {}
    record = {
        "classification": fit.BOOT_CLASS, "arm": "boot", "motherboard_revision": revision,
        "engine_sources_sha256": {name: fit.sha(data) for name, data in core.items()},
        "at_connection_sha256": fit.sha(bus), "at_adaptor_sha256": fit.sha(adaptor),
        "lean_derivation_sha256": fit.sha(lean_source),
        "driver_sha256": fit.sha(Path(__file__).read_bytes()), "fit_driver_sha256": fit.sha(Path(fit.__file__).read_bytes()),
        "machine_clock_hz": pc.model_clock(fit.MODEL)["hz"], "seed": args.seed, "hardware_acceptance": False,
    }
    if fp_derivations:
        record["derived_engine_sources"] = fp_derivations
    if mailboxes is not None:
        record["video_mailboxes_sha256"] = fit.sha(mailbox_source)
    if display_reply is not None:
        record["display_reply_sha256"] = fit.sha(display_reply)
    if profile in clocks.PRIVATE_PROFILES:
        clock = pc.model_clock(fit.MODEL)
        pll_sha256 = clocks.PRIVATE_PROFILES[profile]["pll_ip_sha256"]
        if fit.sha(read(clock["pll_ip"])) != pll_sha256:
            raise ValueError(f"selected {profile} PLL IP differs from its reviewed bytes")
        record.update(clock_profile=profile, pll_ip_sha256=pll_sha256,
                      parent_sha256=clock["parent_sha256"], guest_rates=pc.guest_rates(fit.MODEL))
        if define := clocks.rtl_define(profile):
            record["verilog_define"] = define
    build_id = fit.sha(json.dumps(record, sort_keys=True).encode())[:32]
    if replay:
        for key in record.keys() - {"driver_sha256", "fit_driver_sha256"}:
            if replay.get(key) != record[key]:
                raise ValueError("boot replay input changed: " + key)
        build_id = replay["build_id"]
        if not re.fullmatch("[0-9a-f]{32}", build_id):
            raise ValueError("invalid boot replay endpoint ID")
    pc.authenticate_front_end(cache_root=args.cache_root)
    elaborate = pc.machine_netlist
    standard = pc.component_files
    # RegisteredBoard delegates prepare to the machine module. The function
    # resolves component_files in that module, not on the registered wrapper.
    board = pc.board.delegate
    standard_board = board.component_files

    def component(sources, model):
        files, derived = standard(sources, model)
        return add_core(files, derived, core, derivations, diagnostic_classification=fit.BOOT_CLASS)

    def board_component(spec, sources, *, native=False, model=None):
        files, derived, display = standard_board(spec, sources, native=native, model=model)
        if display_reply is not None:
            name = mailboxes.DISPLAY_CDC
            if files[name] != display_source:
                raise ValueError("the P5 display reply did not consume the captured display crossing")
            files[name] = display_reply
            mailboxes.check_display_clocks(files)
            derived[name] = {"upstream_sha256": fit.sha(display_source), "sha256": fit.sha(display_reply)}
        return files, derived, display

    with patch.object(pc, "component_files", component), patch.object(
            pc, "machine_netlist", lambda *a: boot_netlist(*a, connect=connect, bus=bus, core=core,
                                                          lean_configure=lean_configure, elaborate=elaborate,
                                                          derivations=derivations, mailboxes=mailboxes)), patch.object(
            board, "component_files", board_component):
        output, *_ = board.prepare(pc, args.vendor_archive, args.output, revision, fit.MODEL,
                                  package_build_id=build_id, seed=args.seed)
    if display_reply is not None:
        verify_staged_display_reply(output, mailboxes.DISPLAY_CDC, display_source, display_reply)
    netlist = output / "combined/hps/project/fes_mailbox/pc386_system.v"
    record.update(build_id=build_id, derived_motherboard_sha256=derivations, machine_netlist_sha256=fit.sha(netlist.read_bytes()))
    if replay and (replay["machine_netlist_sha256"] != record["machine_netlist_sha256"]
                   or replay["derived_motherboard_sha256"] != derivations):
        raise ValueError("replayed executable motherboard differs from original")
    receipt = output / "shell-fit.json"
    receipt.write_text(json.dumps(record, indent=2) + "\n")
    print(receipt, flush=True)


if __name__ == "__main__":
    main()
