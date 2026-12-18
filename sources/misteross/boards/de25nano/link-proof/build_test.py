"""Focused fail-closed controls for the real Quartus proof recipe."""
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import types
import unittest
from unittest import mock

SPEC = importlib.util.spec_from_file_location("de25_link_build", Path(__file__).with_name("build.py"))
build = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(build)


def _test_policy(root):
    """scripts/test_policy.py, which owns the DE25 combined-proof capture set."""
    spec = importlib.util.spec_from_file_location(
        "fes_test_policy", Path(root) / "scripts/test_policy.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class RecipeTests(unittest.TestCase):
    def test_package_identity_binds_only_committed_pre_generation_computer_inputs(self):
        previous = build.PROFILE
        self.addCleanup(setattr, build, 'PROFILE', previous)
        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp)
            names = ('integrate-mailbox.tcl', 'fes_link/standard-base-inputs.json', 'unrelated.v')
            for name in names:
                path = project / name; path.parent.mkdir(exist_ok=True)
                path.write_text('original ' + name)
            (project / 'fes_link_proof.qpf').write_text('QUARTUS_VERSION = "26.3"\n'
                'PROJECT_REVISION = "base"\nPROJECT_REVISION = "persona_a"\nPROJECT_REVISION = "persona_b"\n')
            inputs = dict(source_committed=True, control_build_id='1' * 32,
                project_sha256={n: build.sha((project / n).read_bytes()) for n in names})
            def save():
                build.reseal_source_closure(inputs)
                (project / 'inputs.json').write_bytes(build.canonical(inputs))
            save()
            def bind(p, value):
                (p / 'integrate-mailbox.tcl').write_text('computer ' + value)
                (p / 'fes_link/standard-base-inputs.json').write_text('receipt ' + value)
            build.PROFILE = types.SimpleNamespace(identity='fes.de25-standard-zx81-empty-ram16k.v1', bind_identity=bind)
            original = (project / 'inputs.json').read_bytes()
            (project / 'generated-inputs.json').write_text('{}')
            with self.assertRaisesRegex(build.BuildError, 'before generation'):
                build.bind_package_identity(project, '2' * 32)
            self.assertEqual((project / 'inputs.json').read_bytes(), original)
            (project / 'generated-inputs.json').unlink()
            inputs['source_committed'] = False; save()
            with self.assertRaisesRegex(build.BuildError, 'committed inputs'):
                build.bind_package_identity(project, '2' * 32)
            inputs['source_committed'] = True; save()
            build.bind_package_identity(project, '2' * 32)
            result = json.loads((project / 'inputs.json').read_bytes())
            self.assertEqual(result['control_build_id'], '1' * 32)
            self.assertEqual(result['package_build_id'], '2' * 32)
            build.verify_project(project, result)
            with self.assertRaisesRegex(build.BuildError, 'exactly once'):
                build.bind_package_identity(project, '3' * 32)
            self.assertEqual((project / 'unrelated.v').read_text(), 'original unrelated.v')

    @unittest.skipUnless(shutil.which("tclsh"), "requires Tcl")
    def test_standard_pcm_mtbf_audit_rejects_defaults_and_missing_coverage(self):
        source = (build.BOARD / "zx81-standard/pcm-timing.tcl").read_text()
        # Execute the actual report validator, without emulating Quartus paths.
        validator = source[source.index("proc pcm_mtbf_controls "):
                           source.index("proc pcm_path_record ")]
        chains = []
        for index, head in enumerate(("request_meta", "ack_meta", "hold_meta")):
            chains.append(f"Synchronizer Chain #{index}:\n" + "\n".join(
                f"; {key} ; {value} ;" for key, value in (
                    ("Synchronization Node", "fes_audio_inst|audio|" + head),
                    ("Method of Synchronizer Identification", "Forced If Asynchronous"),
                    ("Included in Design MTBF", "Yes"),
                    ("Number of Synchronization Registers in Chain", "2"),
                    ("Worst-Case MTBF (years)", "Greater than 1 Billion"),
                    ("Data Toggle Rate Used in MTBF Calculation - Fd (millions of transitions / sec)", "100.000"),
                    # Source/capture clocks can legitimately have different periods.
                    ("Clock Period (ns)", "10.000"), ("Clock Period (ns)", "81.379"))))
        report = "\n".join(chains)
        cases = {"qualified": report,
                 "default_rate": report.replace("100.000", "12.500", 1),
                 "excluded": report.replace("; Yes ;", "; No ;", 1),
                 "automatic": report.replace("Forced If Asynchronous", "Automatically", 1),
                 "one_stage": report.replace("Chain ; 2 ;", "Chain ; 1 ;", 1),
                 "missing_chain": "\n".join(chains[:2]),
                 "duplicate_chain": report + "\n" + chains[0],
                 "empty": ""}
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            script = directory / "audit.tcl"
            script.write_text(validator + '\nset f [open [lindex $argv 0] r]\n'
                'set text [read $f]\nclose $f\n'
                'if {[catch {pcm_mtbf_controls $text} result]} {puts stderr $result; exit 1}\n'
                'puts [dict size $result]\n')
            for name, text in cases.items():
                with self.subTest(name=name):
                    path = directory / "report.rpt"
                    path.write_text(text)
                    result = subprocess.run(["tclsh", str(script), str(path)],
                                            capture_output=True, text=True, timeout=10)
                    if name == "qualified":
                        self.assertEqual(result.returncode, 0, result.stderr)
                        self.assertEqual(result.stdout.strip(), "3")
                    else:
                        self.assertNotEqual(result.returncode, 0, name)

    def test_linux_base_selection_rejects_boot_phase_and_changed_payload(self):
        previous = build.PROFILE
        self.addCleanup(setattr, build, "PROFILE", previous)
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp) / "project"; output.mkdir()
            directory = output / "artifacts"; directory.mkdir()
            source = output.parent / "linux-boot.core.rbf"
            source.write_bytes(b"fabric payload")
            selected = {"role": "Linux-fabric-configuration-candidate", "size": source.stat().st_size,
                        "sha256": build.sha(source.read_bytes())}
            conversion = {"hps_initialization": "HPS FIRST", "compiled_sof_sha256": "a" * 64,
                          "bootloader_sha256": "b" * 64, "artifacts": {source.name: selected}}
            packaging = {"compiled_sof": {"sha256": "a" * 64}, "bootloader": {"sha256": "b" * 64}}
            build.PROFILE = types.SimpleNamespace(linux_base_artifacts=lambda *_: conversion)
            with mock.patch.object(build, "run") as run:
                selected["role"] = "HPS-first-QSPI-candidate-not-programmed"
                with self.assertRaisesRegex(build.BuildError, "selected Linux fabric"):
                    build.convert_base_rbf(output, directory, output / "base_hps.sof", {}, packaging)
                self.assertFalse((directory / "base.rbf").exists())
                selected["role"] = "Linux-fabric-configuration-candidate"
                source.write_bytes(b"changed payload")
                with self.assertRaisesRegex(build.BuildError, "selected Linux fabric"):
                    build.convert_base_rbf(output, directory, output / "base_hps.sof", {}, packaging)
                self.assertFalse((directory / "base.rbf").exists())
                source.write_bytes(b"fabric payload")
                for name in ("linux-enrich.log", "linux-split.log"):
                    (output.parent / name).write_text(name + " actual conversion\n")
                logs = build.convert_base_rbf(output, directory, output / "base_hps.sof", {}, packaging)
                self.assertFalse((output / "base-convert.log").exists())
                self.assertEqual({name: (output / name).read_text() for name in logs},
                    {"../" + name: name + " actual conversion\n"
                     for name in ("linux-enrich.log", "linux-split.log")})
                self.assertEqual((directory / "base.rbf").read_bytes(), b"fabric payload")
                self.assertEqual(packaging["strategy"], "shared-hps-first-linux-core")
                run.assert_not_called()
            build.PROFILE = None
            with mock.patch.object(build, "run") as run:
                logs = build.convert_base_rbf(output, directory, output / "base_hps.sof",
                                             {"quartus_pfg": Path("quartus_pfg")}, packaging)
                self.assertEqual(logs, ("base-convert.log",))
                self.assertEqual(run.call_args.args[0],
                    ["quartus_pfg", "-c", str(output / "base_hps.sof"), str(directory / "base.rbf")])

    def test_standard_linux_base_uses_captured_shared_phase_converter(self):
        profile = build.load_profile(build.BOARD / "zx81-standard/profile.py")
        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp) / "standard-base/combined/hps/project"
            hps = mock.Mock()
            tools = {"quartus_sh": Path("quartus_sh")}
            with mock.patch.object(profile, "load", return_value=hps) as load:
                self.assertIs(profile.linux_base_artifacts(project, tools),
                              hps.linux_configuration_artifacts.return_value)
            self.assertEqual(load.call_args.args[0], Path(tmp) /
                "functional-source/sources/misteross/boards/de25nano/hps/build.py")
            hps.linux_configuration_artifacts.assert_called_once_with(project.parent, tools["quartus_sh"],
                project / "output_files/base.sof", hps_initialization="HPS FIRST")

    def test_standard_pr_pcm_selection_does_not_change_internal16k_timing_source(self):
        profile = build.load_profile(build.BOARD / "zx81-standard/profile.py")
        path = build.BOARD.parent / "zx81-hps/standard-clocks.sdc"
        original = path.read_bytes()
        selected = profile.pcm_timing_source(original)
        self.assertIn(b'DE25 standard base unexpectedly contains a live PCM crossing', original)
        self.assertNotIn(b'DE25 standard base unexpectedly contains a live PCM crossing', selected)
        self.assertIn(b'.. fes_link pcm-clocks.sdc', selected)
        self.assertEqual(path.read_bytes(), original)
        for changed in (original + original, original.replace(b'set audio_payload', b'set changed_audio_payload', 1)):
            with self.assertRaisesRegex(ValueError, "PCM timing selection changed"):
                profile.pcm_timing_source(changed)

    def test_standard_pr_hps_defaults_are_exact_and_cannot_extend_legacy_policy(self):
        old_profile = build.PROFILE
        self.addCleanup(setattr, build, "PROFILE", old_profile)
        build.PROFILE = build.load_profile(build.BOARD / "zx81-standard/profile.py")
        hps = build.load_hps(build.BOARD.parent / "hps/build.py")
        name = "hps_subsys/ip/hps_subsys/agilex_hps.ip"
        additions = {"ED_en_sim_gen": "true", "FPGA_EMAC0_tx_clk_en": "true",
            "FPGA_EMAC1_tx_clk_en": "true", "FPGA_EMAC2_tx_clk_en": "true", "FPGA_EMAC_PTP_clk_en": "true"}
        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp) / "standard-base/combined/hps/project"
            path = project / name; path.parent.mkdir(parents=True)
            selected = {"vendor_hps_emif_parameters": {name: {"f2sdram_SMMU": "false", "f2s_data_width": "256", "H2F_Width": "128"}},
                "allowed_hps_parameter_changes": {name: {"f2sdram_SMMU": {"before": "false", "after": "true"},
                    "f2s_data_width": {"before": "256", "after": "0"},
                    "H2F_Width": {"before": "128", "after": "0"}}}, "f2sdram_master_profile": "scanout-only",
                "scanout": {"managed_fabric": "managed-scanout-initiators-v4", "hps_initialization": "HPS FIRST",
                    "build_identity_scheme": "standard-pr-computer-v1", "build_id": "1" * 32},
                "standard_zx81": {"scope": "standard-core-board-integration", "runtime_admission": "not-qualified",
                    "computer_offset": 0x10300, "expansion_socket": True, "build_id": "1" * 32}}
            (project.parent / "inputs.json").write_text(json.dumps(selected))
            (project.parent / "vendor-inputs.json").write_text(json.dumps({"source_sha256": {}}))
            def write(parameters):
                body = ''.join(f'<ip:parameter parameterId="{key}"><ip:value>{value}</ip:value></ip:parameter>'
                               for key,value in parameters.items())
                path.write_text('<ip:component xmlns:ip="http://www.accellera.org/XMLSchema/IPXACT/1685-2014" '
                    'xmlns:altera="http://www.altera.com/XMLSchema/IPXact2014/extensions"><ip:vendorExtensions>'
                    '<altera:altera_module_parameters><ip:parameters>' + body + '</ip:parameters>'
                    '</altera:altera_module_parameters></ip:vendorExtensions></ip:component>')
            actual = {**additions, "f2sdram_SMMU": "true", "f2s_data_width": "0", "H2F_Width": "0"}
            with mock.patch.object(build, "load_hps", return_value=hps):
                write(actual); build.verify_hps_inputs(project)
                for change in ({**actual, "ED_en_sim_gen": "false"},
                               {k:v for k,v in actual.items() if k != "FPGA_EMAC0_tx_clk_en"},
                               {**actual, "unreviewed_clock": "true"}):
                    write(change)
                    with self.assertRaisesRegex(build.BuildError, "parameter inventory"):
                        build.verify_hps_inputs(project)
                write(actual); build.PROFILE = None
                with self.assertRaisesRegex(build.BuildError, "parameter inventory"):
                    build.verify_hps_inputs(project)

    def test_combined_client_proof_receipt_matches_captured_sources(self):
        combined = build.BOARD / "zx81-computer"
        build.PROFILE = build.load_profile(combined / "profile.py")
        try:
            frozen = build.capture()
        finally:
            build.PROFILE = None

        root = frozen["repository"]
        # Dated receipts retain their original producer. This branch-local
        # fixture must match the live compiler and runtime input closures.
        receipt_path = root / "sources/misteross/tests/fixtures/de25-combined-proof.json"
        receipt = json.loads(receipt_path.read_text())
        self.assertEqual(receipt["status"], "passed")
        self.assertTrue(receipt["production_source_committed"])
        self.assertEqual(receipt["compiler_source_sha256"],
                         {name: build.sha(data) for name, data in frozen["files"].items()})

        self.assertTrue(receipt["test_source_committed"])
        # The capture set is declared once, in scripts/test_policy.py, so this
        # assertion and the proof that produces the receipt cannot disagree.
        paths = _test_policy(root).de25_combined_proof_paths(root)
        runtime_hashes = {path.relative_to(root).as_posix(): build.sha(path.read_bytes()) for path in paths}
        recorded = receipt["test_runtime_source_sha256"]
        self.assertEqual(set(recorded), set(runtime_hashes))
        if os.environ.get("FES_DE25_COMBINED_RECEIPT", "strict") != "strict":
            # Pull requests: a runtime change runs the proof itself (make
            # sim-fes-de25-combined), so only the ZX81 bench's own inputs
            # must match here. The nightly sets strict and checks every file.
            runtime = "sources/libmister-runtime/"
            recorded = {k: v for k, v in recorded.items() if not k.startswith(runtime)}
            runtime_hashes = {k: v for k, v in runtime_hashes.items() if not k.startswith(runtime)}
        self.assertEqual(recorded, runtime_hashes)
        self.assertEqual(len(receipt["results"]), 14)
        self.assertTrue(all(result["result"] == "passed" for result in receipt["results"]))
        self.assertEqual({result["architecture"] for result in receipt["results"]},
                         {"native", "aarch64-cortex-a76"})

    @unittest.skipUnless(shutil.which("c++"), "requires a C++ compiler")
    def test_captured_runtime_headers_are_the_client_include_closure(self):
        """The receipt pins the runtime headers the client compiles, no more.

        A header outside this closure cannot change what the proof built, so
        hashing it only made the ZX81 receipt stale whenever another core's
        header changed. A header missing from it would leave the proof's
        source snapshot unable to build. Ask the compiler, so the declared list
        in scripts/test_policy.py follows every #include change.
        """
        root = Path(__file__).resolve().parents[5]
        runtime = root / "sources/libmister-runtime"
        bench = Path(__file__).resolve().parent / "zx81-computer"
        units = [bench / "client.cpp", runtime / "src/native/de25_computer.cpp",
                 runtime / "src/native/de25_pr_control.cpp"]
        found = set()
        for unit in units:
            output = subprocess.run(
                ["c++", "-std=c++14", "-MM", "-MG", "-I" + str(runtime / "src"),
                 "-I" + str(runtime / "include"), str(unit)],
                cwd=root, capture_output=True, text=True, check=True).stdout
            for token in output.replace("\\\n", " ").split()[1:]:
                path = (root / token).resolve()
                if path.is_relative_to(runtime.resolve()) and path.suffix in (".h", ".hpp"):
                    found.add(path.relative_to(root.resolve()).as_posix())
        policy = _test_policy(root)
        declared = set(policy.DE25_COMBINED_PROOF_RUNTIME_HEADERS)
        declared.add("sources/libmister-runtime/include/libmister-runtime/runtime.h")
        self.assertEqual(declared, found)

    def test_real_preparation_declares_both_personas_reconfigurable(self):
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp)
            (output / "golden_top.qsf").write_text(
                'set_global_assignment -name DEVICE A5EB013BB23BE4SCS\n'
                'set_global_assignment -name TOP_LEVEL_ENTITY golden_top\n'
                'set_global_assignment -name SDC_FILE ghrd_timing.sdc\n')
            build.write_revisions(output, {"placement": "X2 Y7 X26 Y12", "routing": "X1 Y6 X27 Y13"}, "1" * 32)
            for revision in ("base", "persona_a", "persona_b"):
                qsf = (output/f"{revision}.qsf").read_text()
                self.assertIn("PARTIAL_RECONFIGURATION_PARTITION ON -to slot_inst", qsf)
                self.assertIn("ENABLE_PR_POF_ID ON", qsf)
                self.assertIn("NUM_PARALLEL_PROCESSORS 4", qsf)
                self.assertIn(f"DEVICE {build.DEVICE}", qsf)
                self.assertIn('SDC_FILE ghrd_timing.sdc', qsf)
                self.assertIn('NOT_GATE_PUSH_BACK OFF -to "soc_inst|subsys_periph|fes_pr_control|fes_pr_control|slot_reset"', qsf)
                self.assertIn('VERILOG_MACRO "FES_DE25_PR_BUILD_ID=128\'h' + '1' * 32 + '"', qsf)
                if revision != "base":
                    self.assertIn("root_partition.qdb -to |", qsf)
            self.assertNotIn("VIRTUAL_PIN", (output / "base.qsf").read_text())

    def test_only_exact_duplicate_emif_clock_is_removed(self):
        duplicate = 'create_clock -name EMIF_REF_CLOCK -period "166.6666MHz" [get_ports LPDDR4A_REFCLK_p]'
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp)
            path = output / "ghrd_timing.sdc"
            source = '# retained vendor timing\n' + duplicate + '\nsource ./jtag.sdc\n'
            path.write_text(source)
            receipt = build.remove_duplicate_emif_clock(output)
            self.assertEqual(receipt["owner"], build.EMIF_REFERENCE_CLOCK)
            self.assertEqual(receipt["period_ns"], "6.000")
            self.assertEqual(path.read_text(), source.replace(duplicate,
                '# Generated EMIF SDC owns the 6.000 ns LPDDR4A reference clock.'))
            for changed in ('', source + duplicate + '\n', source.replace('166.6666MHz', '150MHz'),
                            source.replace('LPDDR4A_REFCLK_p', 'OTHER_REFCLK_p')):
                path.write_text(changed)
                with self.assertRaises(build.BuildError):
                    build.remove_duplicate_emif_clock(output)

    def test_tool_qpf_metadata_may_change_but_revision_selection_may_not(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            qpf = root/f"{build.PROJECT}.qpf"
            valid = '# vendor header\nQUARTUS_VERSION = "26.3"\nDATE = "new date"\n' + ''.join(
                f'PROJECT_REVISION = "{r}"\n' for r in ("base", "persona_a", "persona_b"))
            qpf.write_text(valid)
            build.verify_qpf(root)
            qpf.write_text(valid.replace('PROJECT_REVISION = "base"\nPROJECT_REVISION = "persona_a"',
                                        'PROJECT_REVISION = "persona_a"\nPROJECT_REVISION = "base"'))
            build.verify_qpf(root)
            qpf.write_text(valid+'PROJECT_REVISION = "other"\n')
            with self.assertRaises(build.BuildError):
                build.verify_qpf(root)

    def test_region_command_injection_rejected_before_output(self):
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp)/"project"
            with self.assertRaises(build.BuildError):
                build.prepare(output, 'X2 Y7 X26 Y12"\nputs BAD', "X1 Y6 X27 Y13")
            self.assertFalse(output.exists())

    def test_captured_input_mutation_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root/"rtl.v").write_bytes(b"first")
            expected = {"rtl.v": build.sha(b"first")}
            build.verify_files(root, expected)
            (root/"rtl.v").write_bytes(b"second")
            with self.assertRaises(build.BuildError):
                build.verify_files(root, expected)

    def test_fitted_region_checks_import_label_and_exact_coordinates(self):
        region = {"id": "slot0", "instance": "slot_inst", "placement": "X2 Y7 X26 Y12", "routing": "X1 Y6 X27 Y13"}
        row = {"Name": "slot_inst", "Place Region Constraint": "(2, 7) to (26, 12)",
               "Route Region Constraint": "(1, 6) to (27, 13)"}
        build.verify_regions([row], region, "persona_a")
        build.verify_regions([row], region, "base")
        with self.assertRaises(build.BuildError):
            build.verify_regions([{**row, "Name": "other_instance"}], region, "base")
        with self.assertRaises(build.BuildError):
            build.verify_regions([{**row, "Place Region Constraint": "(3, 7) to (26, 12)"}], region, "persona_a")

    def test_vendor_decoded_pof_device_and_uniqueness(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp)/"info.log"
            text = f"Device name: {build.DEVICE}\nPOF0 region ID: 0x01000000\nPOF0 hash: {'A'*64}\n"
            log.write_text(text)
            self.assertEqual(build.vendor_pof(log)["hash"], "a"*64)
            for broken in (text.replace(build.DEVICE, "A5E_OTHER"), text+"POF0 hash: "+"B"*64+"\n", text.replace("POF0 region ID", "POF1 region ID")):
                log.write_text(broken)
                with self.assertRaises(build.BuildError):
                    build.vendor_pof(log)

    def test_pfg_zero_exit_text_must_not_hide_errors(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp)/"info.log"
            valid = f"Device name: {build.DEVICE}\nPOF0 region ID: 0x01000000\nPOF0 hash: {'A'*64}\n"
            missing = "Error\nError info: The SOF file is incomplete.\nError detail: HPS is present but bootloader information is missing\n"
            for failure in (missing, 'Error (19192): incomplete\n', 'Error: bad image\n',
                            'Info: Programming File Generator was unsuccessful.\n'):
                log.write_text(valid + failure)
                with self.assertRaises(build.BuildError):
                    build.vendor_pof(log)
            log.write_text(valid + missing)
            self.assertEqual(build.vendor_pof(log, allow_missing_bootloader=True)["hash"], 'a'*64)
            for unexpected in (valid, valid + missing + 'Error: another error\n'):
                log.write_text(unexpected)
                with self.assertRaises(build.BuildError):
                    build.vendor_pof(log, allow_missing_bootloader=True)
            log.write_text(valid + 'Error Detection CRC\n')
            build.vendor_pof(log)

    def test_pfg_integrity_requires_explicit_success(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp)/"integrity.log"
            log.write_text('   Integrity status: OK\n')
            build.vendor_integrity(log)
            for text in ('', 'Integrity status: FAILED\n', 'Integrity status: OK\nError: bad image\n',
                         'Integrity status: OK\nIntegrity status: OK\n'):
                log.write_text(text)
                with self.assertRaises(build.BuildError):
                    build.vendor_integrity(log)

    def test_hps_packaging_binds_vendor_bootloader_and_recipe(self):
        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp)/'project'; project.mkdir()
            boot = project/'software/u-boot/spl/u-boot-spl-dtb.hex'
            boot.parent.mkdir(parents=True); boot.write_bytes(b'captured bootloader')
            recipe = project/'sof_with_hps.bat'
            recipe.write_text(r'%QUARTUS_ROOTDIR%\bin64\quartus_pfg -c output_files\golden_top.sof output_files\golden_top_hps.sof -o hps_path=software\u-boot\spl\u-boot-spl-dtb.hex' + '\n\npause\n')
            hashes = {p.relative_to(project).as_posix():build.sha(p.read_bytes()) for p in (boot,recipe)}
            metadata = project.parent/'vendor-inputs.json'
            metadata.write_text(json.dumps({'source_sha256':hashes}))
            self.assertEqual(build.hps_boot_packaging(project)['bootloader']['sha256'], hashes[boot.relative_to(project).as_posix()])
            boot.write_bytes(b'different bootloader')
            with self.assertRaises(build.BuildError):
                build.hps_boot_packaging(project)
            boot.write_bytes(b'captured bootloader')
            recipe.write_text(recipe.read_text().replace('golden_top.sof','different.sof'))
            hashes['sof_with_hps.bat'] = build.sha(recipe.read_bytes())
            metadata.write_text(json.dumps({'source_sha256':hashes}))
            with self.assertRaises(build.BuildError):
                build.hps_boot_packaging(project)

    def test_negative_timing_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp); (out/"output_files").mkdir()
            (out/"output_files/base.sta.summary").write_text("Type  : Setup 'board50'\nSlack : -0.001\nTNS   : -0.001\nCorner: Slow fix4 0C Model\n")
            (out/"output_files/base.sta.rpt").write_text("")
            with self.assertRaises(build.BuildError):
                build.timing_summary(out, "base")

    def test_source_closure_seal_recomputes_final_inputs(self):
        inputs = {"project_sha256": {"base.qsf": "a" * 64},
                  "qpf": {"sha256": "b" * 64, "version": "26.3"}}
        build.reseal_source_closure(inputs)
        build.verify_source_closure(inputs)
        self.assertEqual(inputs["source_closure_sha256"], build.source_closure_sha256(inputs))
        inputs["qpf"]["sha256"] = "c" * 64
        with self.assertRaises(build.BuildError):
            build.verify_source_closure(inputs)

    def test_persona_partition_reuse_requires_full_root_preservation(self):
        rows = [{"Statistic": "Total Preserved Core Logic", "root_partition": "99.17%"},
                {"Statistic": "Total Preserved Core Logic", "root_partition": "100.00%"}]
        self.assertEqual(build.verify_partition_reuse(rows, "persona_b")["status"], "passed")
        rows[-1]["root_partition"] = "99.99%"
        with self.assertRaises(build.BuildError):
            build.verify_partition_reuse(rows, "persona_b")

    def test_design_closure_failure_is_not_reported_as_internal_timing_failure(self):
        rows = [{"Panel Name": "Design Closure Summary", "Result Flag": "Fail"}]
        self.assertEqual(build.design_closure_status(rows), "failed")
        self.assertEqual(build.design_closure_status(
            [{"Panel Name": "Design Closure Summary", "Result Flag": "Pass"}]), "passed")
        with self.assertRaises(build.BuildError):
            build.design_closure_status([])

    def test_hps_archive_is_required_before_output_creation(self):
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp) / "project"
            with self.assertRaises(build.BuildError):
                build.prepare(output, "X2 Y7 X26 Y12", "X1 Y6 X27 Y13")
            self.assertFalse(output.exists())


if __name__ == "__main__":
    unittest.main()
