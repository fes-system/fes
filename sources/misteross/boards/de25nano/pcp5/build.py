#!/usr/bin/env python3
"""Integrate the executable P5 into the managed DE25 GHRD as the fes.pcp5 package.

The board is fit_boot.py's lean AT motherboard: the standard DE25 pc386 board
(../pc386/build.py) with the 486DX's CPU and physical read cache replaced by
the P5 (cores/fes-pcp5), EMS and the floppy controller stubbed (lean.py), at
the package's machine clock (clocks.PACKAGE_PROFILE: C0 = 48, 65.277778 MHz,
with the high-clock RTL). Everything else
is pc386's: the HPS DDR window, native capture, firmware, response FIFO storage,
SDC and synchronizer assignments, staged by the same derivations. The
producer (producers/build_pcp5_package.py) builds this module's one model.

The source files are read from the captured closure, so the build record binds
every CPU, connection and profile input the diagnostic fit stages from Git.
The signoff findings are pc386's reviewed bases plus the P5's own advisories
(signoff_bases.py), and pc386's retimed-tension proof runs on the rows its
retimed basis admits.
"""

QUARTUS_NEEDS_VENDOR = "de25"
import json
from functools import partial
from pathlib import Path
import sys
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[2]))
from boards.de25nano.pcp5 import clocks, fit_boot, fit_shell  # noqa: E402

pc = fit_shell.pc
NAME = "pcp5"
DIRECTORY = "pcp5"
CORE_ID = "fes.pcp5"
MODEL = "pcp5"
# pc386's model whose AT integration, guest-rate generator and frontend
# parameters the motherboard keeps (fit_shell.MODEL).
AT_MODEL = fit_shell.MODEL
PROFILE = clocks.PACKAGE_PROFILE
CLOCK = clocks.PRIVATE_PROFILES[PROFILE]
MODELS = {MODEL: clocks.rtl_define(PROFILE)}
COMPONENT = pc.COMPONENT
SDC = pc.SDC
BOARD_SDRAM = pc.BOARD_SDRAM
WINDOW = pc.WINDOW
MINIMAL_SCANOUT = pc.MINIMAL_SCANOUT
ASSIGNMENTS = pc.ASSIGNMENTS
# The P5's endpoint-tension table (signoff_bases.P5_HIERARCHY_TENSION) runs past
# the Design Assistant's default of 5,000 displayed rows a rule (7,125 to 8,852
# on 4abc2fb5c), and the review needs every row. The fit is unaffected.
REPORT_ASSIGNMENTS = (("DESIGN_ASSISTANT_MAX_VIOLATIONS_PER_RULE", "100000"),
                      # The router works on timing at its highest level, which adds no logic.
                      ("ROUTER_TIMING_OPTIMIZATION_LEVEL", "MAXIMUM"))
CLASSIFICATION = "de25-lean-at-executable-pcp5-package"
SIGNOFF_POLICY = "de25-pc386-reviewed-signoff-findings-v1"
# A high-clock package carries the display reply crossing in a hard-RAM
# mailbox (video_mailboxes.py), as its diagnostic fits do.
MAILBOXES = clocks.video_mailboxes(PROFILE)
MAILBOX_SOURCE = pc.BOARD + "pcp5/video_mailboxes.py"
MAILBOX_FILES = ("video_mailboxes.py", "pcp5_cdc_ram.sv") if MAILBOXES else ()
LOCAL_FILES = ("build.py", "signoff_bases.py", "clocks.py", "fit_boot.py", "fit_shell.py", "lean.py",
               CLOCK["pll_ip"], *MAILBOX_FILES)
# Every file the P5 CPU and its connection can read (fit_boot.select_boot).
FP_FILES = tuple(pc.MISTEROSS + "cores/fes-common/rtl/i386/" + name
                 for name in (*fit_shell.FP, *fit_shell.FP_TRANS, *fit_boot.COMMON_I386))


def cpu_sources(root=None):
    """The P5 RTL directory listing: its SystemVerilog modules and the AT bus include."""
    rtl = (Path(root) if root else pc.board.ROOT) / fit_boot.RTL
    return sorted(fit_boot.RTL + path.name for path in rtl.iterdir()
                  if path.is_file() and path.suffix in (".sv", ".svh"))


SOURCES = (set(pc.SOURCES) | {pc.BOARD + "pcp5/" + name for name in LOCAL_FILES} |
           {fit_boot.ADAPTOR, fit_boot.LEAN, *FP_FILES, *cpu_sources()})


FES_BIOS = False


def select_fes_bios():
    global FES_BIOS, SOURCES
    FES_BIOS = True
    SOURCES = SOURCES | pc.fes_bios_sources()


def selected(model=None):
    model = model or MODEL
    if model not in MODELS:
        raise ValueError("pcp5 has no model " + str(model))
    return model


def model_clock(model=None):
    """The package clock: pc386's clock calculation with the P5's reviewed PLL IP and parent."""
    selected(model)
    with clocks.select(pc, PROFILE) as clock:
        return dict(clock)


def guest_rates(model=None):
    selected(model)
    with clocks.select(pc, PROFILE):
        return pc.guest_rates(AT_MODEL)


authenticate_front_end = pc.authenticate_front_end
project_files = pc.project_files
# build_menu_package.authenticate_tools loads the board's Quartus locator through the spec.
load = pc.load


def record_parameters(root, model=None):
    """A producer record's machine parameters: pc386's AT motherboard ones at the package clock,
    the P5 CPU and its x87, native capture with presenter removed, and the reviewed signoff policy."""
    root = Path(root)
    selected(model)
    with clocks.select(pc, PROFILE):
        capture = pc.capture_parameters(AT_MODEL)
    return {"front_end": "yosys-seal-netlist", "guest_rates": json.dumps(guest_rates(model), sort_keys=True),
            "i486": pc.I486, "vbe": pc.VBE,
            **pc.firmware_parameters(root, fes_bios=FES_BIOS),
            "cpu": "pcp5_at_cpu", "x87_present": True, "at_model": AT_MODEL, "lean_motherboard": True,
            "clock_profile": PROFILE, "pll_ip_sha256": CLOCK["pll_ip_sha256"],
            "presenter_removed": True, "native_capture": json.dumps(capture, sort_keys=True),
            "signoff_findings_review_policy": SIGNOFF_POLICY}


def boot_selection(sources):
    """The captured P5 sources, as fit_boot.select_boot reads them from Git."""
    prefix = fit_boot.RTL
    names = [path[len(prefix):] for path in sources if path.startswith(prefix) and "/" not in path[len(prefix):]]
    return fit_boot.select_boot(lambda path: sources[path], fit_boot.ordered_cpu_files(names))


def video_mailboxes(sources):
    """The captured mailbox derivation, or None when the package clock keeps the fabric crossings."""
    if not MAILBOXES:
        return None
    return pc.board.module(sources, MAILBOX_SOURCE, "pcp5_package_video_mailboxes")


def component_files(sources, model=None):
    """pc386's 486DX component with fit_boot's executable P5 motherboard netlist in place of its CPU."""
    selected(model)
    boot = boot_selection(sources)
    core = dict(boot["core"])
    mailboxes = video_mailboxes(sources)
    if mailboxes is not None:
        core.update({name: sources[pc.BOARD + "pcp5/" + name] for name in mailboxes.RTL})
    derivations = {}
    elaborate = partial(pc.machine_netlist, fes_bios=True) if FES_BIOS else pc.machine_netlist

    def netlist(*arguments):
        return fit_boot.boot_netlist(*arguments, connect=boot["connect"], bus=boot["bus"], core=core,
                                     lean_configure=boot["lean_configure"], elaborate=elaborate,
                                     derivations=derivations)

    with clocks.select(pc, PROFILE), patch.object(pc, "machine_netlist", netlist):
        files, derived = pc.component_files(sources, AT_MODEL)
    files, derived = fit_boot.add_core(files, derived, core, derivations, classification=CLASSIFICATION)
    derived["pc386_system.v"].update(model=MODEL, clock_profile=PROFILE,
                                     engine_sources_sha256={name: fit_shell.sha(data) for name, data in core.items()},
                                     at_connection_sha256=fit_shell.sha(boot["bus"]),
                                     at_adaptor_sha256=fit_shell.sha(boot["adaptor"]),
                                     lean_derivation_sha256=fit_shell.sha(boot["lean_source"]))
    if mailboxes is not None:
        derived["pc386_system.v"]["video_mailboxes_sha256"] = fit_shell.sha(sources[MAILBOX_SOURCE])
    if boot["fp_derivations"]:
        derived["pc386_system.v"]["derived_engine_sources"] = boot["fp_derivations"]
    return files, derived


def board_component_files(standard, staged):
    """The board's component files, with the display reply in a hard-RAM mailbox when the package has them.

    staged receives the display crossing and its derivative, for the check of what prepare staged."""
    def component(spec, sources, *, native=False, model=None):
        files, derived, display = standard(spec, sources, native=native, model=model)
        mailboxes = video_mailboxes(sources)
        if mailboxes is not None:
            name = mailboxes.DISPLAY_CDC
            source = sources[pc.board.COMMON + "rtl/" + name]
            if files[name] != source:
                raise ValueError("the P5 display reply did not consume the captured display crossing")
            files[name] = mailboxes.derive_display_reply(source)
            mailboxes.check_display_clocks(files)
            derived[name] = {"upstream_sha256": fit_shell.sha(source), "sha256": fit_shell.sha(files[name])}
            staged[name] = source, files[name]
        return files, derived, display
    return component


class Board:
    """pc386's registered board (response FIFO storage) with the P5's model and signoff table."""

    def __init__(self, registered):
        self.registered = registered
        self.delegate = registered.delegate

    def __getattr__(self, name):
        return getattr(self.registered, name)

    def prepare(self, spec, *arguments, **keywords):
        # The delegate's prepare resolves component_files in its own module.
        staged = {}
        component = board_component_files(self.delegate.component_files, staged)
        with patch.object(self.delegate, "component_files", component):
            prepared = self.registered.prepare(spec, *arguments, **keywords)
        if MAILBOXES:
            [(name, (source, derived))] = staged.items()
            fit_boot.verify_staged_display_reply(prepared[0], name, source, derived)
        return prepared

    def compile_board(self, spec, output, scanout, hps, display, tool):
        from boards.de25nano.scanout import machine_findings

        self.registered.verify_response_fifo_storage(output)
        directory = output / "combined/hps"
        try:
            record = json.loads((output.parent / "build-inputs.json").read_bytes())["parameters"]
            prepared = json.loads((directory / "inputs.json").read_bytes())[self.delegate.RECORD]
        except (OSError, ValueError, KeyError, TypeError) as error:
            raise machine_findings.BuildError("DE25 pcp5 registered fit lacks a recorded or prepared model") from error
        if (record.get("core_id"), record.get("model")) != (CORE_ID, MODEL) or prepared.get("model") != MODEL:
            raise machine_findings.BuildError("DE25 pcp5 registered fit records another core or model")
        with pc.quartus_lease("pro", label="DE25 pcp5 registered fit"):
            artifact = self.delegate.compile_board(spec, output, scanout, hps, display, tool)
            self.registered.verify_response_fifo_storage(output)
            if MAILBOXES:
                # The fit placed the display reply mailbox as a dual-clock M20K.
                mailboxes = pc.load(HERE / "video_mailboxes.py", "de25_pcp5_video_mailboxes")
                report = (directory / "project/output_files/golden_top.fit.rpt").read_text(errors="replace")
                try:
                    fitted = mailboxes.fit_evidence(report)
                except ValueError as error:
                    raise machine_findings.BuildError(str(error)) from error
                print("DE25 pcp5 video mailboxes fitted: " + json.dumps(fitted, sort_keys=True), flush=True)
            basis = machine_findings.bases(CORE_ID)
            drc = (directory / "project/output_files/golden_top.tq.drc.signoff.rpt").read_text()
            proof = pc.load(pc.HERE / "retimed_tension.py", "de25_pcp5_retimed_tension")
            subjects = proof.fit_targets(drc, basis.CPU_CONTROL_TENSION, basis.RETIMED_CONTROL_TENSION,
                                         basis.BIU_RESET_FIT_PROOF, among=basis.TENSION_BASES)
            if subjects:
                proof.collect(output, tool.with_name("quartus_sta"), subjects)
            aliases = proof.reviewed_biu_reset_targets(drc, basis.BIU_RESET_FIT_PROOF)
            if aliases:
                proof.require_biu_reset_fit_proof(drc, proof.retained_targets(output), basis.BIU_RESET_FIT_PROOF)
            return artifact


board = Board(pc.board)


if __name__ == "__main__":
    with patch.object(board.delegate, "component_files", board_component_files(board.delegate.component_files, {})):
        board.delegate.main(sys.modules[__name__])
