"""Exercise source preparation and parameter review without invoking Quartus."""
import copy
from contextlib import redirect_stderr, redirect_stdout
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest import mock
import warnings
import xml.etree.ElementTree as ET
import zipfile


HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("de25_hps_builder", HERE / "build.py")
BUILD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(BUILD)
PREFIX = "Demonstration/SoC_FPGA/GHRD/"
IP = "http://www.accellera.org/XMLSchema/IPXACT/1685-2014"
ALTERA = "http://www.altera.com/XMLSchema/IPXact2014/extensions"
HPS = "hps_subsys/ip/hps_subsys/agilex_hps.ip"
EMIF = "hps_subsys/ip/qsys_top/emif_io96b_hps.ip"
BOOT = "software/u-boot/spl/u-boot-spl-dtb.hex"
PLL = "ip/pll.ip"
ADAPTER = "hps_subsys/ip/hps_subsys/f2sdram_adapter.ip"

def parameter(name, value):
    return (f'<ipxact:parameter parameterId="{name}" type="string">'
            f'<ipxact:name>{name}</ipxact:name><ipxact:value>{value}</ipxact:value>'
            '</ipxact:parameter>')


def component_xml(root_parameters, nested_parameters=None):
    """Use the real IP-XACT packaged-EMIF parameter nesting, not a flat mock."""
    nested = ""
    if nested_parameters is not None:
        nested = (
            '<altera:altera_packaged_subsystems altera:version="1.1">'
            '<altera:altera_internal_packaged_subsystem altera:name="emif_io96b_hps">'
            '<altera:sub_modules><altera:sub_module altera:name="emif_0_lpddr4">'
            '<ipxact:parameters>' + ''.join(parameter(*p) for p in nested_parameters) +
            '</ipxact:parameters></altera:sub_module></altera:sub_modules>'
            '</altera:altera_internal_packaged_subsystem>'
            '</altera:altera_packaged_subsystems>')
    return (f'<ipxact:component xmlns:ipxact="{IP}" xmlns:altera="{ALTERA}">'
            '<ipxact:vendorExtensions><altera:altera_module_parameters>'
            '<ipxact:parameters>' + ''.join(parameter(*p) for p in root_parameters) +
            '</ipxact:parameters></altera:altera_module_parameters>' + nested +
            '</ipxact:vendorExtensions></ipxact:component>').encode()


def vendor_files():
    return {
        "ghrd_timing.sdc": (
            b'# 50MHz board input clock, 150MHz for EMIF refclk\n'
            b'create_clock -name MAIN_CLOCK -period 20 [get_ports CLOCK2_50]\n'
            b'create_clock -name EMIF_REF_CLOCK -period "166.6666MHz" [get_ports DDR4_REFCLK_p]\n'
            b'set_false_path -from [get_ports {CPU_RESET_n}]\n'
            b'source ./jtag.sdc\n'
            b'set_false_path -from [get_ports {KEY[*]}] -to *\n'
            b'set_false_path -from [get_ports {SW[*]}] -to *\n'
            b'set_false_path -from [get_ports {LEDR[*]}] -to *\n'
            b'set_false_path -from * -to [get_ports {LEDR[*]}]\n'
            b'set_false_path -from fpga_reset_n_debounced -to {soc_inst|rst_controller_*|altera_reset_synchronizer_int_chain[1]}\n'),
        "jtag.sdc": b'# Retained vendor JTAG timing contract.\n',
        BOOT: b'00112233445566778899aabbccddeeff\n',
        "software/hps_debug/hps_wipe.s": b'// Retained vendor boot/debug source.\n',
        "custom_ip/f2sdram_adapter/f2sdram_adapter_hw.tcl": b'# Retained custom IP description.\n',
        "custom_ip/f2sdram_adapter/f2sdram_adapter.sv": b'module f2sdram_adapter; endmodule\n',
    }


def system_files():
    """What create.tcl makes, reduced to what the builder reads."""
    return {
        "qsys_top.qsys": b'<system name="qsys_top"/>\n',
        "hps_subsys/hps_subsys.qsys": b'<system name="hps_subsys"/>\n',
        "peripheral_subsys/peripheral_subsys.qsys": (
            '<system xmlns:ip="' + IP + '"><ip:addressSpace><ip:name>pb_cpu_0.m0</ip:name><ip:segments>' +
            ''.join(f'<ip:segment><ip:name>{name}</ip:name><ip:addressOffset>{hex(base)}</ip:addressOffset>'
                    f'<ip:range>{hex(span)}</ip:range></ip:segment>' for name, base, span in
                    (("sysid.control_slave", 0x10000, 8), ("button_pio.s1", 0x10060, 16),
                     ("dipsw_pio.s1", 0x10070, 16), ("led_pio.s1", 0x10080, 16))) +
            '</ip:segments></ip:addressSpace></system>').encode(),
        HPS: component_xml((("device", BUILD.DEVICE), ("H2F_Width", "128"),
                            ("LWH2F_Width", "32"))),
        PLL: component_xml((("gui_reference_clock_frequency", "50.0"),
                           ("gui_output_clock_frequency0", "100.0"), ("gui_use_locked", "true"))),
        EMIF: component_xml((("SYSINFO_DEVICE", BUILD.DEVICE),), (
            ("PHY_REFCLK_FREQ_MHZ", "166.6666"),
            ("PHY_REFCLK_FREQ_MHZ_AUTOSET_EN", "false"),
            ("MEM_CHANNEL_CS_WIDTH", "1"))),
        ADAPTER: component_xml((("DATA_WIDTH", "256"),)),
    }


def write_systems(project, changed=None):
    for name, data in {**system_files(), **(changed or {})}.items():
        path = Path(project) / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)


def handoff_tree():
    """Minimal real SOPCINFO module/connection/parameter/value vocabulary."""
    root = ET.Element("EnsembleReport", {"name": "qsys_top", "kind": "qsys_top"})
    ET.SubElement(root, "module", {"name": "subsys_periph_fes_mailbox",
                  "path": "subsys_periph.fes_mailbox", "kind": "fes_de25_mailbox", "version": "1.0"})
    def module(path, kind, interface, ports):
        item = ET.SubElement(root, "module", {"name": path.replace('.', '_'), "path": path, "kind": kind, "version": "1.0"})
        definition = ET.Element("componentDefinition")
        point = ET.SubElement(ET.SubElement(ET.SubElement(definition, "boundary"), "interfaces"), "interface")
        ET.SubElement(point, "name").text = interface
        listing = ET.SubElement(point, "ports")
        for role, direction, width in ports:
            port = ET.SubElement(listing, "port")
            for key, value in (("role", role), ("direction", direction), ("width", str(width))):
                ET.SubElement(port, key).text = value
        parameter = ET.SubElement(item, "parameter", {"name": "componentDefinition"})
        ET.SubElement(parameter, "value").text = ET.tostring(definition, encoding="unicode")
    module("subsys_periph.fes_ddr_probe", "fes_de25_ddr_probe", "avm", (
        ("address", "Output", 32), ("burstcount", "Output", 5), ("read", "Output", 1),
        ("byteenable", "Output", 16), ("waitrequest", "Input", 1), ("readdata", "Input", 128),
        ("readdatavalid", "Input", 1), ("response", "Input", 2)))
    module("subsys_hps.f2sdram_adapter", "f2sdram_adapter", "axi4_sub", (
        ("araddr", "Input", 32), ("rdata", "Output", 256), ("rresp", "Output", 2),
        ("wdata", "Input", 256), ("wstrb", "Input", 32)))
    identities = (
        ("avalon", "subsys_hps_agilex_hps.lwhps2fpga", "subsys_periph_pb_cpu_0.s0", {
            "addressMapSysInfo": '<address-map>' + ''.join(
                f'<slave name="subsys_periph.{name}" start="{hex(base)}" end="{hex(base + span)}"/>'
                for name, base, span in (("sysid.control_slave", 0x10000, 8), ("button_pio.s1", 0x10060, 16),
                    ("dipsw_pio.s1", 0x10070, 16), ("led_pio.s1", 0x10080, 16),
                    ("fes_mailbox.avs", BUILD.mailbox_base(), 32), ("fes_ddr_probe.avs", BUILD.probe_base(), 128))) + '</address-map>'}),
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_mailbox.avs",
         {"baseAddress": hex(BUILD.mailbox_base())}),
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_mailbox.clk",
         {"clockRateSysInfo": "100000000"}),
        ("reset", "subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_mailbox.reset", {}),
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_ddr_probe.avs", {"baseAddress": hex(BUILD.probe_base())}),
        ("avalon", "subsys_periph_fes_ddr_probe.avm", "subsys_hps_f2sdram_adapter.axi4_sub", {"baseAddress": "0x0"}),
        ("avalon", "subsys_hps_f2sdram_adapter.axi4_man", "subsys_hps_agilex_hps.f2sdram", {"baseAddress": "0x0"}),
        ("avalon", "ext_hps_f2sdram_master.expanded_master", "subsys_hps_f2sdram_adapter.axi4_sub", {"baseAddress": "0x0"}),
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_ddr_probe.clk", {"clockRateSysInfo": "100000000"}),
        ("reset", "subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_ddr_probe.reset", {}),
    )
    for kind, start, end, parameters in identities:
        connection = ET.SubElement(root, "connection", {"kind": kind, "start": start, "end": end})
        for name, value in parameters.items():
            item = ET.SubElement(connection, "parameter", {"name": name})
            ET.SubElement(item, "value").text = value
    return ET.ElementTree(root)


class HpsBuildTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="fes-de25-hps-test-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.archive_number = 0

    def archive(self, *, changed=None, extras=(), missing=()):
        files = vendor_files()
        files.update(changed or {})
        for name in missing:
            files.pop(name)
        archive = self.root / ("vendor-" + str(self.archive_number) + ".zip")
        self.archive_number += 1
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", UserWarning)
            with zipfile.ZipFile(archive, "w") as output:
                for name, data in files.items():
                    output.writestr(PREFIX + name, data)
                for name, data, mode in extras:
                    item = zipfile.ZipInfo(PREFIX + name)
                    item.create_system = 3
                    item.external_attr = mode << 16
                    output.writestr(item, data)
        selected = {
            "format": 1, "board": "de25-nano", "device": BUILD.DEVICE,
            "archive": {"sha256": BUILD.digest(archive), "prefix": PREFIX,
                        "file": archive.name, "url": "https://example.invalid/vendor.zip"},
        }
        return archive, selected, files

    def prepare(self, archive, selected, output=None):
        with mock.patch.object(BUILD, "lock", return_value=selected):
            return BUILD.prepare_project(archive, output or self.root / "prepared")

    def generation_tool(self, directory):
        tool = directory / "quartus/bin/quartus_sh"
        qsys = directory / "qsys/bin/qsys-script"
        qsys.parent.mkdir(parents=True)
        qsys.write_text("#!/bin/sh\nexit 99\n")
        qsys.chmod(0o755)
        return tool

    def write_handoff(self, project, tree=None):
        path = project / "qsys_top/qsys_top.sopcinfo"
        path.parent.mkdir(parents=True, exist_ok=True)
        (tree or handoff_tree()).write(path, encoding="utf-8", xml_declaration=True)
        for name in ("fes_de25_mailbox.vh", "fes_de25_ddr_probe.vh"):
            header = project / "fes_mailbox/generated" / name
            if not header.exists():
                header.parent.mkdir(parents=True, exist_ok=True)
                header.write_bytes((HERE / "generated" / name).read_bytes())
        return path

    def test_selected_commit_blobs_ignore_later_working_tree_changes(self):
        archive, selected, _ = self.archive()
        original = BUILD.fes_sources()
        original["vendor.lock.toml"] = (
            'format = 1\nboard = "de25-nano"\ndevice = "' + BUILD.DEVICE + '"\n'
            '[archive]\nurl = "https://example.invalid/vendor.zip"\nfile = "vendor.zip"\n'
            'prefix = "' + PREFIX + '"\nsha256 = "' + selected["archive"]["sha256"] + '"\n').encode()
        repository = self.root / "frozen-repository"
        hps = repository / "sources/misteross/boards/de25nano/hps"
        for name, data in original.items():
            target = (hps.parent / "build.py" if name == "board_build.py" else
                      hps.parent / "quartus.lock" if name == "quartus.lock" else hps / name)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)

        def git(*arguments):
            return subprocess.check_output(["git", "-C", str(repository), *arguments], stderr=subprocess.PIPE)

        git("init", "-q")
        git("config", "user.name", "FES diagnostic test")
        git("config", "user.email", "fes-test@example.invalid")
        git("add", ".")
        git("commit", "-qm", "frozen source")
        revision = git("rev-parse", "HEAD").decode().strip()
        # Model source edits or a checkout advancing after the driver captures
        # its revision. Neither the lock, offset, script nor RTL may come from it.
        for name in ("fes_de25_mailbox.v", "generated/fes_de25_mailbox.vh",
                     "integrate.tcl", "vendor.lock.toml", "golden_top.v", "golden_top.qsf", "fes_de25_top_reset.v", "fes_de25_top.sdc",
                     "fes_de25_ddr_probe.v", "fes_de25_ddr_probe_hw.tcl", "generated/fes_de25_ddr_probe.vh"):
            (hps / name).write_text("later working-tree input; must never be selected\n")
        output = self.root / "frozen-project"
        with mock.patch.object(BUILD, "ROOT", repository), mock.patch.object(BUILD, "HERE", hps):
            BUILD.prepare_project(archive, output, revision)
        for name, data in original.items():
            folder = output / "project" / ("" if name in BUILD.PROJECT_FILES else "fes_mailbox")
            actual = (folder / name).read_bytes()
            # The build adds its own settings to the project file.
            self.assertEqual(actual[:len(data)] if name == "golden_top.qsf" else actual, data, name)
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertEqual(inputs["fes_revision"], revision)
        self.assertEqual(inputs["source_classification"], "committed")
        self.assertEqual(inputs["vendor_archive_sha256"], selected["archive"]["sha256"])
        self.assertEqual(inputs["mailbox_peripheral_offset"], BUILD.mailbox_base())
        self.assertEqual(inputs["probe_peripheral_offset"], BUILD.probe_base())
        self.assertIn(hex(BUILD.mailbox_base()), (output / "project/integrate-mailbox.tcl").read_text())

    def test_source_change_during_preparation_stops_before_ip_generation(self):
        revision = "b" * 40
        committed = {"fes_revision": revision, "source_classification": "committed"}
        changed = {"base_revision": revision, "source_classification": "working-copy-diagnostic"}
        output = self.root / "race-output"
        error = io.StringIO()
        with mock.patch.object(BUILD, "source_identity", side_effect=(committed, changed)), \
                mock.patch.object(BUILD.BOARD_BUILD, "locate_quartus", return_value=(self.root / "tool", "test-only")), \
                mock.patch.object(BUILD, "prepare_project", return_value=output) as prepare, \
                mock.patch.object(BUILD, "generate_project") as generate, redirect_stderr(error), redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as stopped:
                BUILD.main(["build", "--vendor-archive", str(self.root / "archive.zip"), "--output", str(output)])
            self.assertEqual(stopped.exception.code, 1)
            self.assertIn("source identity changed", error.getvalue())
            self.assertEqual(prepare.call_args.args[2], revision)
            generate.assert_not_called()

    def test_dirty_rtl_is_working_copy_evidence_and_cannot_generate_or_build(self):
        revision = "a" * 40
        with mock.patch.object(BUILD.subprocess, "check_output", side_effect=(revision + "\n", "")):
            committed = BUILD.source_identity()
        self.assertEqual(committed["source_classification"], "committed")
        self.assertEqual(committed["fes_revision"], revision)
        self.assertEqual(len(committed["fes_revision"]), 40)
        self.assertNotIn("base_revision", committed)
        dirty_status = " M sources/misteross/boards/de25nano/hps/fes_de25_mailbox.v\n"
        with mock.patch.object(BUILD.subprocess, "check_output", side_effect=(revision + "\n", dirty_status)):
            dirty = BUILD.source_identity()
        self.assertEqual(dirty["source_classification"], "working-copy-diagnostic")
        self.assertEqual(dirty["base_revision"], revision)
        self.assertNotIn("fes_revision", dirty)

        archive, selected, _ = self.archive()
        for action in ("generate", "build"):
            output = self.root / ("dirty-" + action)
            error = io.StringIO()
            with self.subTest(action=action), \
                    mock.patch.object(BUILD.BOARD_BUILD, "locate_quartus", return_value=(self.root / "quartus_sh", "test-only")), \
                    mock.patch.object(BUILD, "source_identity", return_value=dirty), \
                    mock.patch.object(BUILD, "prepare_project") as prepare, redirect_stderr(error):
                with self.assertRaises(SystemExit) as stopped:
                    BUILD.main([action, "--vendor-archive", str(archive), "--output", str(output)])
                self.assertEqual(stopped.exception.code, 1)
                self.assertIn("requires clean committed source", error.getvalue())
                prepare.assert_not_called()
                self.assertFalse(output.exists())

        # Inspection still exercises the real extractor and records the dirty
        # source as a working copy instead of labelling it as the old HEAD.
        output = self.root / "dirty-project-inspection"
        with mock.patch.object(BUILD, "lock", return_value=selected), \
                mock.patch.object(BUILD, "source_identity", return_value=dirty), \
                mock.patch.object(BUILD.BOARD_BUILD, "locate_quartus") as locate, redirect_stdout(io.StringIO()):
            self.assertEqual(BUILD.main(["project", "--vendor-archive", str(archive),
                                         "--output", str(output)]), 0)
            locate.assert_not_called()
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertEqual(inputs["base_revision"], revision)
        self.assertEqual(inputs["source_classification"], "working-copy-diagnostic")
        self.assertNotIn("fes_revision", inputs)

    def test_extracts_locked_sources_and_excludes_cached_generation(self):
        # golden_top.v and golden_top.qsf are ours. Platform Designer makes the systems' HDL again.
        excluded = (
            "output_files/stale.v", "dni/stale.qsys", "db/stale.ip",
            "incremental_db/stale.v", "greybox_tmp/stale.v", "ip/core/synth/stale.v",
            "ip/core/core.sopcinfo", "hps_subsys/hps_subsys.qsys.legacy", "golden_top.v",
            "qsys_top.qsys", "jtag_subsys/jtag_subsys.qsys", HPS, EMIF, PLL,
            "golden_top.qsf", "hps_subsys/hps_subsys/synth/hps_subsys.v", "jtag_subsys/jtag_subsys/jtag_subsys_bb.v",
        )
        archive, selected, files = self.archive(extras=tuple(
            (name, b"do not import cached compiler bytes", stat.S_IFREG | 0o644)
            for name in excluded))
        output = self.root / "extracted"
        recorded = BUILD.extract_vendor(archive, output, selected)
        self.assertEqual(set(recorded), set(files))
        for name, data in files.items():
            self.assertEqual((output / name).read_bytes(), data)
            self.assertEqual(recorded[name], hashlib.sha256(data).hexdigest())
        for name in excluded:
            self.assertFalse((output / name).exists(), name)

    def test_archive_hash_and_symlink_inputs_fail_before_extraction(self):
        archive, selected, _ = self.archive()
        wrong = copy.deepcopy(selected)
        wrong["archive"]["sha256"] = "0" * 64
        output = self.root / "no-output"
        with self.assertRaisesRegex(ValueError, "regular file matching"):
            BUILD.extract_vendor(archive, output, wrong)
        self.assertFalse(output.exists())
        link = self.root / "archive-link.zip"
        link.symlink_to(archive)
        with self.assertRaisesRegex(ValueError, "regular file matching"):
            BUILD.extract_vendor(link, output, selected)
        self.assertFalse(output.exists())

    def test_archive_rejects_unsafe_paths_links_and_duplicate_sources(self):
        cases = (
            ("../escaped.v", stat.S_IFREG | 0o644),
            ("/absolute.v", stat.S_IFREG | 0o644),
            ("windows\\escaped.v", stat.S_IFREG | 0o644),
            ("linked.v", stat.S_IFLNK | 0o777),
            ("pipe.v", stat.S_IFIFO | 0o600),
            ("socket.v", stat.S_IFSOCK | 0o600),
            ("jtag.sdc", stat.S_IFREG | 0o644),
        )
        for index, (name, mode) in enumerate(cases):
            with self.subTest(member=name):
                archive, selected, _ = self.archive(extras=((name, b"untrusted", mode),))
                with self.assertRaisesRegex(ValueError, "unsafe|duplicate"):
                    BUILD.extract_vendor(archive, self.root / ("reject-" + str(index)), selected)
        self.assertFalse((self.root / "escaped.v").exists())

    def test_missing_required_vendor_input_is_rejected(self):
        archive, selected, _ = self.archive(missing=("custom_ip/f2sdram_adapter/f2sdram_adapter_hw.tcl",))
        with self.assertRaisesRegex(ValueError, "missing custom_ip/f2sdram_adapter/f2sdram_adapter_hw.tcl"):
            BUILD.extract_vendor(archive, self.root / "missing", selected)

    def test_preparation_preserves_hps_boot_bytes_and_refuses_existing_outputs(self):
        archive, selected, files = self.archive()
        output = self.prepare(archive, selected)
        project = output / "project"
        for name in (BOOT, "software/hps_debug/hps_wipe.s", "jtag.sdc"):
            self.assertEqual((project / name).read_bytes(), files[name], name)
        vendor = json.loads((output / "vendor-inputs.json").read_text())
        for name, data in files.items():
            self.assertEqual(vendor["source_sha256"][name], hashlib.sha256(data).hexdigest())
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertEqual(inputs["physical_mailbox_address"], "not-established")
        self.assertEqual(inputs["boot_firmware_compatibility"], "not-qualified")
        self.assertNotIn("timing_acceptance", inputs)
        qsf = (project / "golden_top.qsf").read_text()
        self.assertIn('IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox"', qsf)
        self.assertIn("NUM_PARALLEL_PROCESSORS 4", qsf)
        (output / "retained-sof").write_bytes(b"previous artifact")
        with self.assertRaises(FileExistsError):
            self.prepare(archive, selected, output)
        self.assertEqual((output / "retained-sof").read_bytes(), b"previous artifact")

    def test_constraint_repair_keeps_emif_and_generated_pll_clock_ownership(self):
        archive, selected, files = self.archive()
        output = self.prepare(archive, selected)
        repaired = (output / "project/ghrd_timing.sdc").read_text()
        self.assertIn('-period "166.6666MHz" [get_ports LPDDR4A_REFCLK_p]', repaired)
        self.assertNotIn('MAIN_CLOCK', repaired)
        original_exceptions = [line for line in files["ghrd_timing.sdc"].decode().splitlines()
                               if line.startswith("set_false_path")]
        surviving_exceptions = [line for line in repaired.splitlines()
                                if line.startswith("set_false_path")]
        self.assertEqual(surviving_exceptions, [line for line in original_exceptions
                         if "KEY[*]" in line or "SW[*]" in line])
        self.assertNotIn("set_false_path -from [get_ports {LED[*]}]", repaired)
        self.assertNotIn("set_false_path -from system_reset_n", repaired)
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertEqual(len(inputs["reviewed_constraint_repairs"]["removed_unmatched_exceptions"]), 4)
        self.assertIn("MAIN_CLOCK", inputs["reviewed_constraint_repairs"]["removed_duplicate_reference_clock"])

    def test_our_top_replaces_the_vendor_top(self):
        archive, selected, files = self.archive()
        output = self.prepare(archive, selected)
        project = output / "project"
        top = (project / "golden_top.v").read_bytes()
        self.assertEqual(top, (HERE / "golden_top.v").read_bytes())
        self.assertNotIn("golden_top.v", json.loads((output / "vendor-inputs.json").read_text())["source_sha256"])
        for name in (BOOT, "jtag.sdc"):
            self.assertEqual((project / name).read_bytes(), files[name], name)
        qsf = (project / "golden_top.qsf").read_text()
        self.assertIn("VERILOG_FILE fes_mailbox/fes_de25_top_reset.v", qsf)
        self.assertIn("SDC_FILE fes_mailbox/fes_de25_top.sdc", qsf)
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertEqual(inputs["source_sha256"]["golden_top.v"], hashlib.sha256(top).hexdigest())

    def test_top_qualifies_every_fabric_reset_and_leaves_the_pll_reset_alone(self):
        top = (HERE / "golden_top.v").read_text()
        for connection in (".rst (ninit_done)", ".locked (pll_locked)", ".pll_locked (pll_locked)",
                           ".ninit_done (ninit_done)", ".reset_reset_n (top_reset_n)",
                           ".h2f_warm_reset_handshake_reset_ack (1'b1)",
                           ".emif_hps_emif_ref_clk_0_clk (LPDDR4A_REFCLK_p)", "negedge top_reset_n"):
            self.assertEqual(top.count(connection), 1, connection)

    def test_changed_duplicate_clock_contract_fails_closed(self):
        original = vendor_files()["ghrd_timing.sdc"]
        archive, selected, _ = self.archive(changed={
            "ghrd_timing.sdc": original.replace(b"-name MAIN_CLOCK", b"-name OTHER_CLOCK")})
        with self.assertRaisesRegex(ValueError, "contract changed"):
            self.prepare(archive, selected)

    def create(self, output, changed=None):
        """Run create_systems with files in place of what qsys-script makes."""
        def script(argv, directory, log, env=None):
            self.assertIn("--script=fes_mailbox/create.tcl", argv)
            write_systems(directory, changed)

        with mock.patch.object(BUILD, "run_logged", side_effect=script):
            BUILD.create_systems(output / "project", Path("qsys-script"))

    def test_systems_come_from_our_script_only(self):
        archive, selected, _ = self.archive()
        output = self.prepare(archive, selected)
        project = output / "project"
        self.assertEqual([path for path in project.rglob("*") if path.suffix in (".qsys", ".ip")], [])
        self.assertEqual((project / "fes_mailbox/create.tcl").read_bytes(), (HERE / "create.tcl").read_bytes())
        self.create(output)
        with self.assertRaisesRegex(ValueError, "already has"):
            self.create(output)

    def test_our_script_makes_every_system_and_ip_file_of_the_project(self):
        script = (HERE / "create.tcl").read_text().replace("$periph_ip", "ip/peripheral_subsys")
        made, folder = {"ip/pll.ip"}, ""
        script = script.replace("$jtag_ip/$master.ip", "$master.ip").replace("$jtag_ip", "ip/jtag_subsys")
        for line in script.splitlines():
            if match := re.match(r"start_system (\S+)", line):
                made.add(match[1])
                folder = match[1].rpartition("/")[0]
            elif match := re.match(r"component \S+ (ip/\S+\.ip)", line):
                name = match[1].replace("$translator", "ace5lite_cache_coherency_translator_0")
                made.add((folder + "/" if folder else "") + name)
        for master in re.search(r"foreach master \{([^}]+)\}", script)[1].split():
            made.add(f"jtag_subsys/ip/jtag_subsys/{master}.ip")
        listed = re.findall(r"^set_global_assignment -name (?:QSYS_FILE|IP_FILE) (\S+)$",
                            (HERE / "golden_top.qsf").read_text(), re.M)
        self.assertEqual(sorted(made), sorted(listed))

    def test_changed_device_or_led_pin_in_our_project_file_fails_closed(self):
        archive, selected, _ = self.archive()
        sources = BUILD.fes_sources()
        for index, (before, after, message) in enumerate((
                (b"A5EB013BB23BE4SCS", b"A5EB013BB23BE4SR1", "device differs"),
                (b"PIN_DF35 -to LED[0]", b"PIN_AB1 -to LED[0]", "LED pin contract changed"),
                (b'"1.1-V" -to LED[7]', b'"1.2-V" -to LED[7]', "LED pin contract changed"))):
            changed = {**sources, "golden_top.qsf": sources["golden_top.qsf"].replace(before, after)}
            changed["vendor.lock.toml"] = b""
            self.assertNotEqual(changed["golden_top.qsf"], sources["golden_top.qsf"])
            with self.subTest(change=before), mock.patch.object(BUILD, "fes_sources", return_value=changed), \
                    mock.patch.object(BUILD, "lock", return_value=selected), \
                    self.assertRaisesRegex(ValueError, message):
                BUILD.prepare_project(archive, self.root / ("project-change-" + str(index)))

    def test_our_project_file_places_every_port_of_our_top(self):
        text = (HERE / "golden_top.qsf").read_text()
        location = re.findall(r'^set_location_assignment PIN_(\w+) -to (\S+)$', text, re.M)
        standard = re.findall(r'^set_instance_assignment -name IO_STANDARD "[^"]+" -to (\S+)$', text, re.M)
        ports = [port for _, port in location]
        self.assertEqual(len({pin for pin, _ in location}), len(location))
        self.assertEqual(sorted(set(ports)), sorted(ports))
        self.assertEqual(sorted(standard), sorted(ports))
        top = (HERE / "golden_top.v").read_text()
        for name in {re.sub(r"\[\d+\]$", "", port) for port in ports}:
            self.assertRegex(top, r"\b" + name + r"\b")

    def test_created_clocks_that_differ_from_the_constraints_are_rejected(self):
        original = system_files()
        for index, (name, before, after, message) in enumerate((
                (PLL, b">50.0<", b">48.0<", "clock contract"),
                (PLL, b">100.0<", b">125.0<", "clock contract"),
                (PLL, b">true<", b">false<", "clock contract"),
                (EMIF, b">166.6666<", b">200.0<", "reference frequency"),
                (EMIF, b">false<", b">true<", "reference frequency"))):
            with self.subTest(change=index):
                archive, selected, _ = self.archive()
                output = self.prepare(archive, selected, self.root / ("clock-" + str(index)))
                changed = original[name].replace(before, after)
                self.assertNotEqual(changed, original[name])
                with self.assertRaisesRegex(ValueError, message):
                    self.create(output, {name: changed})
                self.assertFalse((output / "systems.json").exists())

    def test_parameter_inventory_includes_packaged_emif_ddr_settings(self):
        archive, selected, _ = self.archive()
        output = self.prepare(archive, selected)
        self.create(output)
        recorded = BUILD.created_hps_parameters(output)
        self.assertEqual(set(recorded), {HPS, ADAPTER, EMIF})
        inventory = recorded[EMIF]
        self.assertEqual(inventory, BUILD.module_parameters(output / "project" / EMIF))
        self.assertEqual(inventory["SYSINFO_DEVICE"], BUILD.DEVICE)
        self.assertEqual(inventory["submodule/emif_0_lpddr4/MEM_CHANNEL_CS_WIDTH"], "1")
        self.assertEqual(inventory["submodule/emif_0_lpddr4/PHY_REFCLK_FREQ_MHZ"], "166.6666")

    def scanout_handoff(self):
        tree = handoff_tree()
        root = tree.getroot()
        for item in list(root):
            if item.tag == "module" and item.get("path") == "subsys_periph.fes_ddr_probe":
                root.remove(item)
            elif item.tag == "connection" and any(
                    name in str(item.attrib) for name in ("fes_ddr_probe", "ext_hps_f2sdram_master")):
                root.remove(item)
        route = ET.SubElement(root, "connection", {"kind": "avalon",
            "start": "subsys_periph_fes_scanout.avm", "end": "subsys_hps_f2sdram_adapter.axi4_sub"})
        ET.SubElement(ET.SubElement(route, "parameter", {"name": "baseAddress"}), "value").text = "0"
        address = root.find("connection[@start='subsys_hps_agilex_hps.lwhps2fpga']/parameter/value")
        mapping = ET.fromstring(address.text)
        mapping.remove(mapping.find("slave[@name='subsys_periph.fes_ddr_probe.avs']"))
        ET.SubElement(mapping, "slave", {"name": "subsys_periph.fes_scanout_guard.avs", "start": "0x10200", "end": "0x10300"})
        address.text = ET.tostring(mapping, encoding="unicode")
        for kind, start, end in (("clock", "clk_100.out_clk", "subsys_hps_f2sdram_adapter.clock"),
                                 ("reset", "rst_in.out_reset", "subsys_hps_f2sdram_adapter.reset"),
                                 ("clock", "clk_100.out_clk", "subsys_hps_agilex_hps.f2sdram_axi_clock"),
                                 ("reset", "rst_in.out_reset", "subsys_hps_agilex_hps.f2sdram_axi_reset")):
            connection = ET.SubElement(root, "connection", {"kind": kind, "start": start, "end": end})
            if kind == "clock":
                ET.SubElement(ET.SubElement(connection, "parameter", {"name": "clockRateSysInfo"}), "value").text = "100000000"
        return tree

    def test_scanout_only_profile_requires_exclusive_actual_routes_and_removes_probe_window(self):
        project = self.root / "isolated"
        self.write_handoff(project, self.scanout_handoff())
        record = BUILD.verify_scanout_memory_handoff(project)
        self.assertEqual(record["master_count"], 1)
        self.assertEqual(record["master"], "subsys_periph_fes_scanout.avm")
        self.assertFalse(any('fes_ddr_probe' in r['name'] for r in record['peripheral_slave_map']))
        for fault in ("extra-master", "duplicate", "missing", "wrong-base", "direct-hps", "probe-instance", "debug-instance", "probe-map", "clock-rate", "missing-reset"):
            tree = self.scanout_handoff(); root = tree.getroot()
            route = root.find("connection[@start='subsys_periph_fes_scanout.avm']")
            if fault in ("extra-master", "duplicate"):
                extra = copy.deepcopy(route)
                if fault == "extra-master": extra.set("start", "unexpected.master")
                root.append(extra)
            elif fault == "missing": root.remove(route)
            elif fault == "wrong-base": route.find("parameter/value").text = "0x1000"
            elif fault == "direct-hps":
                ET.SubElement(root, "connection", {"kind": "avalon", "start": "bypass.master", "end": "subsys_hps_agilex_hps.f2sdram1"})
            elif fault == "clock-rate":
                root.find("connection[@end='subsys_hps_agilex_hps.f2sdram_axi_clock']/parameter/value").text = "50000000"
            elif fault == "missing-reset":
                root.remove(root.find("connection[@end='subsys_hps_agilex_hps.f2sdram_axi_reset']"))
            elif fault in ("probe-instance", "debug-instance"):
                ET.SubElement(root, "module", {"path": "subsys_periph.fes_ddr_probe" if fault == "probe-instance" else "subsys_debug.hps_f2sdram"})
            else:
                address = root.find("connection[@start='subsys_hps_agilex_hps.lwhps2fpga']/parameter/value")
                mapping = ET.fromstring(address.text)
                ET.SubElement(mapping, "slave", {"name": "subsys_periph.fes_ddr_probe.avs", "start": "0x10100", "end": "0x10180"})
                address.text = ET.tostring(mapping, encoding="unicode")
            self.write_handoff(project, tree)
            with self.subTest(fault=fault), self.assertRaisesRegex(ValueError, "scanout-only"):
                BUILD.verify_scanout_memory_handoff(project)

    def test_memory_profile_selection_does_not_relax_default_probe_requirements(self):
        project = self.root / "profile"
        self.write_handoff(project, self.scanout_handoff())
        with self.assertRaisesRegex(ValueError, "DDR probe"):
            BUILD.verify_memory_handoff(project, {})
        for inputs in ({"f2sdram_master_profile": "unknown"}, {"f2sdram_master_profile": "scanout-only"},
                       {"scanout": {"linux_dma": {"master_ownership": "scanout-only"}}}):
            with self.assertRaises(ValueError): BUILD.verify_memory_handoff(project, inputs)
        inputs = {"f2sdram_master_profile": "scanout-only", "scanout": {"linux_dma": {"master_ownership": "scanout-only"}}}
        self.assertEqual(BUILD.verify_memory_handoff(project, inputs)[0], "scanout_memory")

    def test_probe_preparation_checks_all_peripheral_slaves_and_exports_response_master(self):
        archive, selected, files = self.archive()
        output = self.prepare(archive, selected)
        inputs = json.loads((output / "inputs.json").read_text())
        self.assertIn("pending", inputs["peripheral_slave_map"])
        self.write_handoff(output / "project")
        regions = BUILD.verify_probe_handoff(output / "project")["peripheral_slave_map"]
        self.assertEqual(len(regions), 6)
        self.assertEqual(regions[-1], {"name": "subsys_periph.fes_ddr_probe.avs", "base": 0x10100, "span": 128})
        script = (output / "project/integrate-mailbox.tcl").read_text()
        self.assertIn("baseAddress 0x10100", script)
        self.assertIn("EXPORT_OF fes_ddr_probe.avm", script)
        self.assertIn("subsys_periph.fes_probe_mem subsys_hps.f2sdram_adapter_axi4_sub", script)
        self.assertNotIn("@TOP_SYSTEM@", script)
        hw = (output / "project/fes_mailbox/fes_de25_ddr_probe_hw.tcl").read_text()
        self.assertIn("avm avm_response response Input 2", hw)
        self.assertNotIn("avm avm_write", hw)
        tree = handoff_tree()
        item = tree.getroot().find("connection/parameter[@name='addressMapSysInfo']/value")
        item.text = item.text.replace('start="0x10080" end="0x10090"', 'start="0x10100" end="0x10110"')
        self.write_handoff(output / "project", tree)
        with self.assertRaisesRegex(ValueError, "overlapping peripheral"):
            BUILD.verify_probe_handoff(output / "project")

    def test_probe_handoff_requires_read_response_width_clock_and_preserved_jtag_route(self):
        project = self.root / "probe-handoff"
        self.write_handoff(project)
        verified = BUILD.verify_probe_handoff(project)
        self.assertEqual(verified["read_master_data_bits"], 128)
        self.assertEqual(verified["vendor_f2sdram_data_bits"], 256)
        self.assertEqual(verified["response_bits"], 2)
        for fault in ("response", "width", "jtag", "reset", "clock", "base"):
            tree = handoff_tree()
            root = tree.getroot()
            if fault in ("response", "width"):
                item = root.find("module[@path='subsys_periph.fes_ddr_probe']/parameter/value")
                definition = ET.fromstring(item.text)
                role = "response" if fault == "response" else "readdata"
                port = next(p for p in definition.findall("boundary/interfaces/interface/ports/port") if p.findtext("role") == role)
                port.find("width").text = "1" if fault == "response" else "64"
                item.text = ET.tostring(definition, encoding="unicode")
            elif fault == "jtag":
                root.remove(root.find("connection[@start='ext_hps_f2sdram_master.expanded_master']"))
            elif fault == "reset":
                root.remove(root.find("connection[@end='subsys_periph_fes_ddr_probe.reset']"))
            else:
                name = "clockRateSysInfo" if fault == "clock" else "baseAddress"
                end = "subsys_periph_fes_ddr_probe.clk" if fault == "clock" else "subsys_periph_fes_ddr_probe.avs"
                root.find("connection[@end='" + end + "']/parameter[@name='" + name + "']/value").text = "0"
            self.write_handoff(project, tree)
            with self.subTest(fault=fault), self.assertRaisesRegex(ValueError, "DDR probe"):
                BUILD.verify_probe_handoff(project)

    def test_native_f2h_disable_is_limited_to_the_exact_canonical_menu_profile(self):
        smmu = {HPS: {"f2sdram_SMMU": {"before": "false", "after": "true"}}}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes({}), {})
        maintenance = {"allowed_hps_parameter_changes": smmu}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(maintenance), smmu)
        managed = copy.deepcopy(maintenance)
        managed["scanout"] = {"managed_fabric": "managed-scanout-initiators-v4",
            "build_identity_scheme": "canonical-functional-record-v2", "hps_initialization": "HPS FIRST"}
        managed["f2sdram_master_profile"] = "scanout-only"
        managed["allowed_hps_parameter_changes"][HPS]["f2s_data_width"] = {"before": "256", "after": "0"}
        managed["allowed_hps_parameter_changes"][HPS]["H2F_Width"] = {"before": "128", "after": "0"}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(managed), managed["allowed_hps_parameter_changes"])
        window = copy.deepcopy(managed)
        window["f2sdram_master_profile"] = "scanout+window"
        window["allowed_hps_parameter_changes"][HPS]["f2sdram_data_width"] = {"before": "256", "after": "128"}
        adapter = "hps_subsys/ip/hps_subsys/f2sdram_adapter.ip"
        window["allowed_hps_parameter_changes"][adapter] = {"DATA_WIDTH": {"before": "256", "after": "128"}}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(window), window["allowed_hps_parameter_changes"])
        coh = copy.deepcopy(window)
        coh["scanout"]["linux_dma"] = {"coherent_arena": True}
        coh["allowed_hps_parameter_changes"][HPS].pop("f2s_data_width")
        coh["allowed_hps_parameter_changes"][HPS]["f2s_SMMU"] = {"before": "false", "after": "true"}
        coh["allowed_hps_parameter_changes"][HPS]["f2s_address_width"] = {"before": "40", "after": "32"}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(coh), coh["allowed_hps_parameter_changes"])
        cases = []
        for key, value in (("managed_fabric", "managed-scanout-initiators-v3"),
                           ("build_identity_scheme", "diagnostic-source-profile"),
                           ("hps_initialization", "FPGA FIRST")):
            changed = copy.deepcopy(managed); changed["scanout"][key] = value; cases.append(changed)
        for key in ("scanout", "f2sdram_master_profile", "allowed_hps_parameter_changes"):
            changed = copy.deepcopy(managed); changed.pop(key); cases.append(changed)
        for parameter, value in (("f2s_data_width", {"before": "256", "after": "128"}),
                                 ("H2F_Width", {"before": "128", "after": "64"}),
                                 ("LWH2F_Width", {"before": "32", "after": "0"}),
                                 ("f2sdram_data_width", {"before": "256", "after": "0"})):
            changed = copy.deepcopy(managed); changed["allowed_hps_parameter_changes"][HPS][parameter] = value; cases.append(changed)
        # The v3 set, which kept the full bridge for the on-chip memory, is no longer reviewed.
        changed = copy.deepcopy(managed); del changed["allowed_hps_parameter_changes"][HPS]["H2F_Width"]; cases.append(changed)
        changed = copy.deepcopy(window); del changed["allowed_hps_parameter_changes"][adapter]; cases.append(changed)
        changed = copy.deepcopy(window); changed["f2sdram_master_profile"] = "scanout-only"; cases.append(changed)
        for changed in cases:
            with self.subTest(profile=changed), self.assertRaises(ValueError):
                BUILD.reviewed_hps_parameter_changes(changed)

    def test_standard_board_uses_the_exact_managed_hps_changes_without_package_admission(self):
        build_id = "00112233445566778899aabbccddeeff"
        selected = {"f2sdram_master_profile": "scanout-only", "scanout": {
            "managed_fabric": "managed-scanout-initiators-v4", "hps_initialization": "HPS FIRST",
            "build_identity_scheme": "standard-board-integration-source-profile", "build_id": build_id},
            "standard_zx81": {"scope": "standard-core-board-integration", "runtime_admission": "not-qualified",
                "computer_offset": 0x10300, "expansion_socket": False, "build_id": build_id},
            "allowed_hps_parameter_changes": {HPS: {
                "f2sdram_SMMU": {"before": "false", "after": "true"},
                "f2s_data_width": {"before": "256", "after": "0"},
                "H2F_Width": {"before": "128", "after": "0"}}}}
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(selected), selected["allowed_hps_parameter_changes"])
        pr = copy.deepcopy(selected)
        pr["scanout"]["build_identity_scheme"] = "standard-pr-computer-v1"
        pr["standard_zx81"]["expansion_socket"] = True
        self.assertEqual(BUILD.reviewed_hps_parameter_changes(pr), selected["allowed_hps_parameter_changes"])
        for value in (False, None, 1):
            changed = copy.deepcopy(pr); changed["standard_zx81"]["expansion_socket"] = value
            with self.subTest(pr_socket=value), self.assertRaises(ValueError):
                BUILD.reviewed_hps_parameter_changes(changed)
        for key, value in (("scope", "package"), ("runtime_admission", "qualified"),
                           ("computer_offset", 0x10200), ("expansion_socket", True),
                           ("build_id", "f" * 32), ("build_id", "0" * 32)):
            changed = copy.deepcopy(selected); changed["standard_zx81"][key] = value
            with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                BUILD.reviewed_hps_parameter_changes(changed)
        for parameter in ("H2F_Width", "emif_frequency"):
            changed = copy.deepcopy(selected)
            changed["allowed_hps_parameter_changes"][HPS][parameter] = {"before": "128", "after": "64"}
            with self.subTest(parameter=parameter), self.assertRaises(ValueError):
                BUILD.reviewed_hps_parameter_changes(changed)

    def test_generation_rejects_changed_original_hps_and_nested_ddr_parameters(self):
        cases = ((HPS, "H2F_Width", "64"), (EMIF, "MEM_CHANNEL_CS_WIDTH", "2"))
        for index, (name, parameter_id, value) in enumerate(cases):
            with self.subTest(parameter=parameter_id):
                archive, selected, files = self.archive()
                output = self.prepare(archive, selected, self.root / ("generation-" + str(index)))
                tool = self.generation_tool(self.root / ("tools-" + str(index)))

                def injected_generation(argv, directory, log, env=None):
                    # Only the parameter-review gate is under test. No fake
                    # Quartus result or successful compiler evidence is emitted.
                    Path(log).write_text("test-injected parameter mutation\n")
                    if "--script=fes_mailbox/create.tcl" in argv:
                        write_systems(directory)
                    if "--generate_project_ip_files" in argv:
                        path = Path(directory) / name
                        tree = ET.parse(path)
                        parameters = tree.findall(".//{" + IP + "}parameter")
                        item = next(item for item in parameters
                                    if item.get("parameterId") == parameter_id)
                        item.find("{" + IP + "}value").text = value
                        tree.write(path, encoding="utf-8", xml_declaration=True)

                with mock.patch.object(BUILD, "run_logged", side_effect=injected_generation):
                    with self.assertRaisesRegex(ValueError, "changed original HPS/EMIF parameters"):
                        BUILD.generate_project(output, tool, "parameter-review unit test")
                report = json.loads((output / "hps-emif-parameter-review.json").read_text())
                changes = report["changed_original_module_parameters"][name]
                key = parameter_id if name == HPS else "submodule/emif_0_lpddr4/" + parameter_id
                self.assertEqual(changes[key]["after"], value)
                self.assertEqual(report["boot_firmware_compatibility"], "not-qualified")
                self.assertEqual((output / "project" / BOOT).read_bytes(), files[BOOT])
                self.assertFalse((output / "build.json").exists())

    def test_generation_reviews_original_parameters_and_boot_data_without_promoting_acceptance(self):
        for mutate_boot in (False, True):
            with self.subTest(mutate_boot=mutate_boot):
                archive, selected, files = self.archive()
                output = self.prepare(archive, selected,
                                      self.root / ("boot-review-" + str(mutate_boot)))
                tool = self.generation_tool(self.root / ("boot-tools-" + str(mutate_boot)))

                def injected_generation(argv, directory, log, env=None):
                    Path(log).write_text("test parameter/boot review stage\n")
                    if "--script=fes_mailbox/create.tcl" in argv:
                        write_systems(directory)
                    if "--generate_project_ip_files" in argv:
                        self.write_handoff(Path(directory))
                        if mutate_boot:
                            (Path(directory) / BOOT).write_bytes(b"changed original vendor boot data")

                with mock.patch.object(BUILD, "run_logged", side_effect=injected_generation):
                    if mutate_boot:
                        with self.assertRaisesRegex(ValueError, "changed vendor boot data"):
                            BUILD.generate_project(output, tool, "parameter-review unit test")
                    else:
                        BUILD.generate_project(output, tool, "parameter-review unit test")
                        self.assertEqual((output / "project" / BOOT).read_bytes(), files[BOOT])
                report = json.loads((output / "hps-emif-parameter-review.json").read_text())
                self.assertEqual(report["changed_original_module_parameters"], {})
                self.assertEqual(report["boot_firmware_compatibility"], "not-qualified")
                self.assertFalse((output / "build.json").exists())
                if not mutate_boot:
                    generated = json.loads((output / "generation.json").read_text())
                    self.assertEqual(generated["mailbox_instance"], "subsys_periph.fes_mailbox")
                    self.assertEqual(generated["physical_mailbox_address"], "not-established")

    def test_generated_handoff_requires_instance_upstream_bridge_offset_clock_and_reset(self):
        project = self.root / "handoff-project"
        path = self.write_handoff(project)
        verified = BUILD.verify_mailbox_handoff(project)
        self.assertEqual(verified["peripheral_offset"], BUILD.mailbox_base())
        self.assertEqual(verified["clock_hz"], 100000000)
        self.assertEqual(verified["sha256"], BUILD.digest(path))
        self.assertEqual(verified["physical_mailbox_address"], "not-established")
        for fault in ("wrong_kind", "duplicate_instance", "wrong_base", "wrong_clock_rate",
                      "missing_upstream_bridge", "missing_mailbox_bridge", "missing_clock", "missing_reset"):
            with self.subTest(fault=fault):
                tree = handoff_tree()
                root = tree.getroot()
                if fault == "wrong_kind":
                    root.find("module").set("kind", "unrelated_registers")
                elif fault == "duplicate_instance":
                    root.append(copy.deepcopy(root.find("module")))
                elif fault in ("wrong_base", "wrong_clock_rate"):
                    name = "baseAddress" if fault == "wrong_base" else "clockRateSysInfo"
                    item = root.find("connection/parameter[@name='" + name + "']/value")
                    item.text = "0x0" if fault == "wrong_base" else "50000000"
                else:
                    index = {"missing_upstream_bridge": 0, "missing_mailbox_bridge": 1,
                             "missing_clock": 2, "missing_reset": 3}[fault]
                    root.remove(root.findall("connection")[index])
                self.write_handoff(project, tree)
                with self.assertRaisesRegex(ValueError, "mailbox instance|connectivity differs|offset or vendor clock"):
                    BUILD.verify_mailbox_handoff(project)

    def test_parent_slave_names_take_the_exported_interface_whichever_form_was_saved(self):
        hps = ('<?xml version="1.0"?>\n<ipxact:component xmlns:ipxact="http://www.accellera.org/XMLSchema/IPXACT/1685-2014"'
               ' xmlns:altera="http://www.altera.com/XMLSchema/IPXact2014/extensions"><ipxact:vendorExtensions>'
               '<altera:interface_mapping altera:name="f2sdram_adapter_axi4_sub" altera:internal="f2sdram_adapter.axi4_sub"'
               ' altera:type="axi4" altera:dir="end"/></ipxact:vendorExtensions></ipxact:component>\n')
        slave = ("&amp;lt;address-map&amp;gt;&amp;lt;slave name='parent/subsys_hps.{}' start='0x0'"
                 " end='0x100000000' datawidth='256' /&amp;gt;&amp;lt;/address-map&amp;gt;")
        results = {}
        for form in ("f2sdram_adapter.axi4_sub", "f2sdram_adapter_axi4_sub"):
            project = self.root / form
            (project / "hps_subsys").mkdir(parents=True)
            (project / "peripheral_subsys").mkdir()
            (project / "hps_subsys/hps_subsys.qsys").write_text(hps)
            path = project / "peripheral_subsys/peripheral_subsys.qsys"
            path.write_text("<system>" + slave.format(form) + "</system>\n")
            rewritten = BUILD.canonical_parent_slaves(project)
            self.assertEqual(rewritten, ["f2sdram_adapter.axi4_sub"] if "." in form else [])
            self.assertEqual(BUILD.canonical_parent_slaves(project), [])
            results[form] = path.read_bytes()
        self.assertEqual(len(set(results.values())), 1)
        self.assertIn(b"parent/subsys_hps.f2sdram_adapter_axi4_sub'", results["f2sdram_adapter.axi4_sub"])
        project = self.root / "unexported"
        (project / "hps_subsys").mkdir(parents=True)
        (project / "peripheral_subsys").mkdir()
        (project / "hps_subsys/hps_subsys.qsys").write_text(hps)
        (project / "peripheral_subsys/peripheral_subsys.qsys").write_text(
            "<system>" + slave.format("agilex_hps.f2sdram") + "</system>\n")
        with self.assertRaisesRegex(ValueError, "unexported HPS subsystem slave: agilex_hps.f2sdram"):
            BUILD.canonical_parent_slaves(project)

    def test_sub_ip_pairs_take_path_order_and_the_ips_own_files_stay(self):
        def pair(path):
            return (f'set_global_assignment -library "lib" -name QIP_FILE [file join $::quartus(qip_path) "{path}.qip"]\n'
                    f'set_global_assignment -library "lib" -name SOURCE_FILE [file join $::quartus(qip_path) "{path}.sopcinfo"]\n')
        head = pair("emif/synth/emif") + "\n"
        subs = [pair("emif/synth/ip/emif/" + name + "/" + name) for name in ("lpddr4", "refclk_gpio", "refclk_bridge")]
        tail = 'set_global_assignment -name VERILOG_FILE [file join $::quartus(qip_path) "emif.v"]\n'
        results = {}
        for label, order in (("seen", (0, 1, 2)), ("swapped", (0, 2, 1))):
            path = self.root / label / "ip/emif/emif.qip"
            path.parent.mkdir(parents=True)
            path.write_text(head + "".join(subs[i] for i in order) + tail)
            rewritten = BUILD.canonical_sub_ip_order(self.root / label)
            self.assertEqual(rewritten, [] if label == "swapped" else ["ip/emif/emif.qip"])
            self.assertEqual(BUILD.canonical_sub_ip_order(self.root / label), [])
            results[label] = path.read_text()
        self.assertEqual(results["seen"], results["swapped"])
        self.assertTrue(results["seen"].startswith(head) and results["seen"].endswith(tail))
        self.assertLess(results["seen"].index("refclk_bridge.qip"), results["seen"].index("refclk_gpio.qip"))

    def test_failed_subprocess_retains_diagnostic_output(self):
        log = self.root / "failed-command.log"
        with self.assertRaisesRegex(ValueError, r"command failed \(7\); retained"):
            BUILD.run_logged([sys.executable, "-c", "print('DE25 diagnostic command failed'); raise SystemExit(7)"],
                             self.root, log)
        self.assertIn("DE25 diagnostic command failed", log.read_text())

    def test_ip_generation_exports_the_platform_designer_heap_cap(self):
        log = self.root / "ip-generation.log"
        with mock.patch.dict(os.environ, {"FES_QSYS_JAVA_XMX": "7g", "JAVA_TOOL_OPTIONS": "-Dfes.keep=1"}, clear=False), \
                mock.patch.object(BUILD.subprocess, "run", return_value=mock.Mock(returncode=0)) as run:
            BUILD.run_logged(["/opt/quartus/bin/quartus_ipgenerate", "--generate_project_ip_files", "golden_top"],
                             self.root, log)
            BUILD.run_logged(["/opt/quartus/bin/quartus_sh", "--flow", "compile", "golden_top"], self.root, log)
        ip_env = run.call_args_list[0].kwargs["env"]
        self.assertIn("-Xmx7g", ip_env["_JAVA_OPTIONS"])
        self.assertIn("-Xmx7g", ip_env["JAVA_TOOL_OPTIONS"])
        self.assertIn("-Dfes.keep=1", ip_env["JAVA_TOOL_OPTIONS"])
        self.assertIsNone(run.call_args_list[1].kwargs["env"])

    def test_compile_rejects_missing_or_empty_sof_without_success_receipt(self):
        for empty_file in (False, True):
            with self.subTest(empty_file=empty_file):
                archive, selected, _ = self.archive()
                output = self.prepare(archive, selected,
                                      self.root / ("missing-sof-" + str(empty_file)))
                if empty_file:
                    artifact = output / "project/output_files/golden_top.sof"
                    artifact.parent.mkdir()
                    artifact.write_bytes(b"")
                with mock.patch.object(BUILD, "run_logged"):
                    with self.assertRaisesRegex(ValueError, "no nonempty HPS diagnostic SOF"):
                        BUILD.compile_project(output, self.root / "quartus_sh")
                self.assertFalse((output / "build.json").exists())

    @unittest.skipUnless(shutil.which("tclsh"), "Tcl parser is required for quoting round-trip")
    def test_absolute_output_path_is_literal_in_generated_tcl(self):
        archive, selected, _ = self.archive()
        output = self.prepare(archive, selected, self.root /
                              'output with $undefined [error FES_UNSAFE] "quotes" \\slash\nnewline')
        script = (output / "project/integrate-mailbox.tcl").read_text()
        assignment = next(line for line in script.splitlines()
                          if line.startswith("set peripheral_system "))
        result = subprocess.run(
            [shutil.which("tclsh")], text=True, capture_output=True, check=True,
            input=assignment + '\nputs [binary encode hex [encoding convertto utf-8 $peripheral_system]]\n')
        expected = str(output / "project/peripheral_subsys/peripheral_subsys.qsys")
        self.assertEqual(result.stdout.strip(), expected.encode().hex(), result.stderr)
        self.assertNotIn("@PERIPHERAL_SYSTEM@", script)
        self.assertNotIn("@MAILBOX_BASE@", script)


if __name__ == "__main__":
    unittest.main()
