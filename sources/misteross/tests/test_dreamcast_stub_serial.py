"""The opt-in Dreamcast fit with the SH7091 SCI and SCIF as register stubs."""

from contextlib import ExitStack, nullcontext, redirect_stderr
from io import StringIO
from hashlib import sha256
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

from boards.de25nano.dreamcast import build
from boards.de25nano.display import build as display

_missing = object()
_previous_build = sys.modules.get("build", _missing)
sys.modules["build"] = build
try:
    from boards.de25nano.dreamcast import managed
finally:
    if _previous_build is _missing:
        sys.modules.pop("build", None)
    else:
        sys.modules["build"] = _previous_build

ARCHIVE = Path(os.environ.get("FES_DE25_VENDOR_ARCHIVE",
                              "/data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip"))
OPTS = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
FITTED = ["--wet-wip-profile", managed.WET_WIP_PROFILE, "--holly-city", "--city-preserve-ta-reset"]
KEY, POLICY, MACRO = build.STUB_SERIAL_KEY, build.STUB_SERIAL_POLICY, build.STUB_SERIAL_MACRO
SH4 = build.RTL / "sh4"
SERIAL = ("fes_sh7091.sv", "fes_sh7091_sci.sv", "fes_sh7091_scif.sv", "fes_sh7091_serial_async.sv")


def preprocessed(name, *macros):
    return [line for line in subprocess.run(
        ["verilator", "-E", "-P", *("-D" + macro for macro in macros), str(SH4 / name)],
        check=True, capture_output=True, text=True).stdout.splitlines() if line.strip()]


class DreamcastStubSerialTests(unittest.TestCase):
    def test_selector_is_opt_in_on_the_fitted_command_line(self):
        self.assertFalse(managed.parse_args(["build", *OPTS, *FITTED]).stub_serial)
        for action in ("project", "synth", "build"):
            args = managed.parse_args([action, *OPTS, *FITTED, "--stub-serial"])
            self.assertTrue(args.stub_serial and args.holly_city and args.city_preserve_ta_reset)
            self.assertEqual(args.package, action == "build")
            self.assertTrue(all(getattr(args, flag) for flag in managed.WET_WIP_FLAGS))
        with redirect_stderr(StringIO()) as stderr, self.assertRaises(SystemExit):
            managed.parse_args(["project", *OPTS, "--wip", "--stub-serial"])
        self.assertIn("requires --wet-wip-profile", stderr.getvalue())

    def test_record_identity_and_package_refusals(self):
        scanout = Mock()
        abi = managed.menu.ABI
        scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
        version = "Version 26.3.0 Build 114 fixture sha256:"
        tools = {name: version + h * 64 for name, h in
                 (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
        flags = {key: True for key in managed.WET_WIP_FLAGS}
        wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "pfg_native_identity": version + "2" * 64,
               "city_renderer": True, "city_preserve_ta_reset": True}

        def record(**overrides):
            return managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40,
                                        tools, {"toolchain": "quartus"}, 4, **(flags | overrides))

        sealed = json.loads(record(**wet))
        raw = record(**wet, stub_serial=True)
        lean = json.loads(raw)
        self.assertNotIn(KEY, sealed["parameters"])
        self.assertEqual(lean["parameters"], sealed["parameters"] | {KEY: POLICY})
        self.assertEqual(lean["source_inputs"], sealed["source_inputs"])
        self.assertNotEqual(lean["identities"]["design"], sealed["identities"]["design"])
        self.assertNotEqual(managed.build_identity(raw), managed.build_identity(record(**wet)))
        with self.assertRaisesRegex(ValueError, "require the fixed wet WIP profile"):
            record(stub_serial=True)
        # Timing evidence reads the audio policy of a stub record; the fitted
        # review, the wet admission and the package export are what refuse it.
        self.assertTrue(managed.signoff.record_audio(sealed) and managed.signoff.record_audio(lean))
        self.assertTrue(managed.signoff.record_wet_profile(lean))
        with self.assertRaisesRegex(ValueError, "no fitted signoff"):
            managed.package_manifest(raw, None, wip=True, live_video=True)
        with self.assertRaisesRegex(ValueError, "no fitted signoff"):
            managed.signoff.require_wet_admission(lean, {"package_timing_admission": True}, None,
                                                  wip=True, live_video=True)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp, "result/managed")
            directory.mkdir(parents=True)
            (directory.parent / "build-inputs.json").write_bytes(raw)
            with self.assertRaisesRegex(ValueError, "no fitted signoff"):
                managed.signoff.bindings(directory)
        with self.assertRaisesRegex(ValueError, "serial stub records cannot export a package"):
            with patch.object(managed.signoff, "require_wet_admission"):
                managed.package_manifest(raw, None, wip=True, live_video=True)

    def test_board_staging_requires_the_wet_managed_profile(self):
        wet = dict(managed=True, board_gdrom=True, wet_audio_ref=True, stub_serial=True)
        for options in ({"managed": False}, {"wet_audio_ref": False}):
            with self.subTest(options=options), self.assertRaisesRegex(ValueError, "serial stubs require"):
                build.prepare(Path("unused"), **(wet | options))
        with self.assertRaisesRegex(ValueError, "serial stubs require the fixed wet WIP profile"):
            managed.prepare(None, Path("unused"), None, "1" * 40, 1, stub_serial=True)
        with self.assertRaisesRegex(ValueError, "serial stubs require the fixed wet WIP profile"):
            managed.build(SimpleNamespace(stub_serial=True, wet_wip_profile=None), None, None, None)

    def test_board_staging_differs_only_by_the_macro_and_its_record(self):
        # Vendor pin, EMIF and audio steps are stand-ins, as in the wet profile test.
        hps = SimpleNamespace()
        tools = {"de25_hps_tools": hps, "de25_display_tools": display}

        def board_top(directory, *_args, **_kwargs):
            (directory / (build.PROJECT + ".sv")).write_text("// Synthetic board boundary\n")
            return {}, {}, {}

        def audio_stage(directory, *_args):
            for name in build.audio.RTL:
                (directory / name).write_text("// Synthetic audio boundary\n")

        with tempfile.TemporaryDirectory() as temp:
            staged = {}
            with patch.object(build, "load", side_effect=lambda _, tool: tools[tool]), \
                    patch.object(build, "board_top", side_effect=board_top), \
                    patch.object(build.audio, "stage", side_effect=audio_stage):
                for name in ("sealed", "lean"):
                    project = Path(temp, name)
                    project.mkdir()
                    build.prepare(project, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, aica_audio=True,
                                  aica_wet_dsp=True, aica_wave_service=True, wet_audio_ref=True,
                                  stub_serial=name == "lean")
                    staged[name] = {file.name: file.read_bytes() for file in project.iterdir() if file.is_file()}
        sealed, lean = staged["sealed"], staged["lean"]
        qsf = build.PROJECT + ".qsf"
        self.assertEqual(sealed.keys(), lean.keys())
        self.assertEqual({name for name in sealed if sealed[name] != lean[name]}, {qsf, "inputs.json"})
        # Both selections compile the same canonical serial sources.
        for name in SERIAL:
            self.assertEqual(lean[name], (SH4 / name).read_bytes())
        before, after = sealed[qsf].decode().splitlines(), lean[qsf].decode().splitlines()
        self.assertEqual([line for line in after if line != MACRO], before)
        self.assertEqual(after.count(MACRO), 1)
        self.assertEqual(managed.stub_serial_qsf(lean[qsf].decode(), "", selected=True), [MACRO])
        self.assertEqual(managed.stub_serial_qsf(sealed[qsf].decode(), "", selected=False), [])
        self.assertIn(build.GDROM_SNAPSHOT_MACRO, after)
        old, new = json.loads(sealed["inputs.json"]), json.loads(lean["inputs.json"])
        self.assertNotIn(KEY, old)
        self.assertEqual(new.pop(KEY), POLICY)
        self.assertNotEqual(new["source_sha256"].pop(qsf), old["source_sha256"].pop(qsf))
        self.assertEqual(new, old)

    def test_macro_reaches_both_qsfs_exactly_when_recorded(self):
        self.assertEqual(managed.stub_serial_qsf(MACRO + "\n", "", selected=True), [MACRO])
        self.assertEqual(managed.stub_serial_qsf("", "", selected=False), [])
        for local, shell, selected in ((MACRO + "\n", "", False), ("", "", True), (MACRO + "\n" + MACRO, "", True),
                                       (MACRO + "=2\n", "", True), (MACRO + "\n", MACRO, True)):
            with self.subTest(local=local, shell=shell), self.assertRaisesRegex(ValueError, "unexpected"):
                managed.stub_serial_qsf(local, shell, selected=selected)
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp, "hps/project")
            local = project / "dreamcast"
            local.mkdir(parents=True)
            inputs = project.parent / "inputs.json"

            def stage(*, record, receipt, board, local_qsf, combined_qsf):
                inputs.write_text(json.dumps({"dreamcast": {
                    **({KEY: POLICY} if receipt else {}),
                    "board_inputs": {KEY: POLICY} if board else {}}}))
                (local / (build.PROJECT + ".qsf")).write_text("fixture\n" + (MACRO + "\n" if local_qsf else ""))
                (project / "golden_top.qsf").write_text("fixture\n" + (MACRO + "\n" if combined_qsf else ""))
                return managed.verify_stub_serial_inputs(
                    project, {"parameters": {KEY: POLICY} if record else {}})

            names = ("record", "receipt", "board", "local_qsf", "combined_qsf")
            self.assertTrue(stage(**dict.fromkeys(names, True)))
            self.assertFalse(stage(**dict.fromkeys(names, False)))
            for selected in (False, True):
                for name in names:
                    state = dict.fromkeys(names, selected) | {name: not selected}
                    with self.subTest(state=state), self.assertRaisesRegex(ValueError, "serial stub"):
                        stage(**state)
            stage(**dict.fromkeys(names, True))
            inputs.write_text(json.dumps({"dreamcast": {KEY: "other", "board_inputs": {KEY: POLICY}}}))
            with self.assertRaisesRegex(ValueError, "mismatched"):
                managed.verify_stub_serial_inputs(project, {"parameters": {KEY: POLICY}})

    def test_fit_stops_after_timing_and_before_any_fitted_review(self):
        for meets_timing in (True, False):
            with self.subTest(meets_timing=meets_timing), tempfile.TemporaryDirectory() as temp, ExitStack() as stack:
                root = Path(temp)
                output = root / "out"
                selected = output / "managed"
                local = selected / "combined/hps/project/dreamcast"
                local.mkdir(parents=True)
                (local.parent / "golden_top.qsf").write_text("fixture\n")
                (local.parent.parent / "inputs.json").write_text(
                    json.dumps({"dreamcast": {"icache_validity_build_id": "identity"}}))
                tools = {"quartus": root / "quartus_sh", "qsys": root / "qsys-script", "pfg": root / "pfg"}
                hps = SimpleNamespace(run_logged=lambda *_, **__: None)
                scanout = SimpleNamespace(generate=lambda *_, **__: None, compile_project=Mock())
                clocks = [{"clock": clock, "type": kind} for clock in
                          ("dreamcast_guest|fabric_pll|machine_pll_outclk0",
                           "dreamcast_guest|fabric_pll|machine_pll_outclk1", "DRAM_CLK")
                          for kind in ("Setup", "Hold")]
                for obj, attr, value in (
                        (managed.menu, "authenticate_tools",
                         (tools, {"quartus": "26.3 sha256:00", "pfg": "26.3 sha256:11"})),
                        (managed.signoff.wet_hps_compat, "pfg_digests", {"launcher": "11", "native": "22"}),
                        (managed.menu, "require_clean_source", ("repository", "1" * 40)),
                        (managed.menu, "execution_environment", {}), (managed.menu, "execution_inputs", {}),
                        (managed.menu, "controlled_environment", nullcontext()),
                        (managed.dreamcast, "quartus_lease", nullcontext()),
                        (managed, "build_record", b'{"parameters": {}, "source_inputs": {}}'),
                        (managed, "build_identity", "identity"),
                        (managed, "prepare", (scanout, selected, None, hps, None, local)),
                        (managed.dreamcast, "make_ip", None),
                        (managed, "verify_wet_wip_inputs", None), (managed, "verify_mmu_cam_inputs", None),
                        (managed, "verify_icache_validity_inputs", None),
                        (managed, "verify_gdrom_copy_publish_inputs", {}),
                        (managed, "verify_holly_reciprocal_inputs", None), (managed, "verify_gdrom_route", None),
                        (managed.holly_city, "verify_generated_ip", {}),
                        (managed.signoff, "verify_project_sources", None),
                        (managed.menu, "timing_evidence",
                         {"all_reported_timing_pass": meets_timing, "timing_checks": clocks})):
                    stack.enter_context(patch.object(obj, attr, return_value=value))
                stack.enter_context(patch.object(managed, "ROOT", root))
                record = managed.build_record
                prepare = managed.prepare
                review = stack.enter_context(patch.object(managed.menu.async_inputs, "collect"))
                collect = stack.enter_context(patch.object(managed.signoff, "collect"))
                export = stack.enter_context(patch.object(managed, "export_package"))
                args = managed.parse_args(["build", "--output", str(output), "--vendor-archive", "vendor.zip",
                                           *FITTED, "--stub-serial"])
                message = ("serial stub fit met timing but has no fitted review" if meets_timing
                           else "did not meet the clock targets")
                with self.assertRaisesRegex(ValueError, message):
                    managed.build(args, scanout, root / "vendor.zip", output)
                self.assertTrue(record.call_args.kwargs["stub_serial"])
                self.assertTrue(prepare.call_args.kwargs["stub_serial"])
                self.assertTrue(prepare.call_args.kwargs["city_renderer"])
                scanout.compile_project.assert_called_once()
                self.assertTrue((output / "timing.json").is_file())
                for later in (review, collect, export):
                    later.assert_not_called()

    @unittest.skipUnless(ARCHIVE.is_file(), "needs the locked DE25 vendor archive")
    def test_staged_project_differs_only_by_the_macro_and_its_receipts(self):
        scanout = Mock()
        abi = managed.menu.ABI
        scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
        version = "Version 26.3.0 Build 114 fixture sha256:"
        tools = {name: version + h * 64 for name, h in
                 (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
        flags = {key: True for key in managed.WET_WIP_FLAGS}
        wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "city_renderer": True, "city_preserve_ta_reset": True}
        stage = {key: True for key in ("gdrom", "live_video", "wip", "native_aica", "aica_sdram", "aica_audio",
                                       "aica_wet_dsp", "aica_wave_service", "mmu_cam_m20k", "icache_validity_tdp",
                                       "holly_stream_reciprocal", "holly_gouraud_reciprocal")}
        self.assertEqual(set(stage), set(flags))
        # Compare on the real City profile. Only the full serial selection has
        # the reviewed QSF. Neither selection is an ordinary release package.
        wet.update(mmu_off=True, lean_telemetry=True, jtag_loader=False, cpu_hdmi=True)
        flags["mmu_cam_m20k"] = stage["mmu_cam_m20k"] = False
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=managed.ROOT, text=True).strip()
        signoff, city = managed.signoff, managed.holly_city
        with tempfile.TemporaryDirectory() as temp:
            projects = {}
            for name, options in (("sealed", {}), ("stub", {"stub_serial": True})):
                raw = managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40, tools,
                                           {"toolchain": "quartus"}, 4, pfg_native_identity=version + "2" * 64,
                                           **flags, **wet, **options)
                fields, identity = json.loads(raw), managed.build_identity(raw)
                # A wet fit stages its identity as managed.build does, then runs these checks.
                local = managed.prepare(managed.menu.scanout(managed.ROOT), Path(temp, name), ARCHIVE, revision, 4,
                                        icache_validity_build_id=identity, holly_gouraud_build_id=identity,
                                        **stage, **wet, **options)[-1]
                managed.verify_wet_wip_inputs(local.parent, fields)
                managed.verify_mmu_cam_inputs(local.parent, fields)
                self.assertTrue(signoff.record_hps_only_loader(fields))
                self.assertTrue(signoff.record_wet_profile(fields, diagnostic_only=True))
                self.assertIs(city.soul_combat_sources(fields["source_inputs"]), city.BURST_CPU_HDMI_SOURCES)
                signoff.verify_audio_sources(local.parent, fields["source_inputs"], wet_parameters=fields["parameters"])
                with self.assertRaisesRegex(ValueError, "CPU HDMI requires the private MMU-off measurement"):
                    signoff.record_audio(fields)
                if name == "sealed":
                    managed.verify_holly_reciprocal_inputs(local.parent, fields)
                    managed.verify_icache_validity_inputs(local.parent, fields)
                else:
                    # Check all compiled City sources before proving the extra
                    # macro cannot inherit the measured settings.
                    receipt = json.loads((local.parent.parent / "inputs.json").read_text())["dreamcast"]
                    city.verify_stage(local.parent, fields, receipt, hps_only_loader=True)
                    with self.assertRaisesRegex(ValueError, "unexpected staged burst QSF"):
                        managed.verify_holly_reciprocal_inputs(local.parent, fields)
                projects[name] = local.parent, fields
            (sealed, sealed_fields), (stub, fields) = projects["sealed"], projects["stub"]
            sealed_qsf, qsf = ((project / "golden_top.qsf").read_text().splitlines() for project in (sealed, stub))
            self.assertEqual([line for line in qsf if line != MACRO], sealed_qsf)
            self.assertEqual(qsf.count(MACRO), 1)
            local_qsf = "dreamcast/" + build.PROJECT + ".qsf"
            self.assertEqual((stub / local_qsf).read_text().count(MACRO), 1)
            self.assertNotIn("FES_DC_STUB_SERIAL", (sealed / local_qsf).read_text())
            # Compare the complete inventory in both directions, including extra files.
            def compiled(project):
                return {p.name: sha256(p.read_bytes()).hexdigest() for p in (project / "dreamcast").glob("*.sv")}

            self.assertEqual(compiled(sealed), compiled(stub))
            for project in (sealed, stub):
                signoff.verify_reviewed_source(project, "dreamcast/fes_sh7091_dmac.sv",
                                               city.BURST_RTL[city.SH4 + "fes_sh7091_dmac.sv"])
                signoff.verify_reviewed_source(project, "dreamcast/" + build.PROJECT + ".sv",
                                               "90135cf448e9495b26d770f7469d9d1b377e646a1be0849f51321c509cce5340")
                wrapper = project / "dreamcast" / (build.PROJECT + ".sv")
                original = wrapper.read_bytes()
                waits = (b",\n                     .T_RCD_PS(22500), .T_RP_PS(22500), .T_RAS_PS(45000),"
                         b"\n                     .T_RC_PS(67500), .T_RRD_PS(15000)")
                self.assertEqual(original.count(waits), 1)
                # Retain the checked pre-refresh wrapper as well as the pre-field revision.
                refresh = b"        .refresh_allow(1'b1),\n        .refresh_owed(),\n"
                self.assertEqual(original.count(refresh), 1)
                before_refresh = original.replace(refresh, b"")
                self.assertEqual(sha256(before_refresh).hexdigest(),
                                 "cdc75ef62629967fd7df1120c625fe0611f910d8c5067e6cbd454e2d1952e910")
                prior = before_refresh.replace(b"    wire pvr_field_number;\n", b"").replace(
                    b".pvr_field_number(pvr_field_number),", b".pvr_field_number(),")
                self.assertEqual(sha256(prior).hexdigest(),
                                 "81e9547613825565574862c96dc9118059f443e67dd6f02e6957beb5d5505671")
                # Keep the sticky host alarm separate from the video-only
                # pulse that interrupts field history. Undo only this wiring
                # and the PCM monitor to recover the prior video-only board.
                for new, old in (
                    (b"    wire video_copy_fault;\n", b""),
                    (b"        .video_fault(video_copy_fault),\n", b""),
                    (b".capture_interrupted(capture_hold || video_copy_fault ||",
                     b".capture_interrupted(capture_hold || capture_transfer_fault ||"),
                ):
                    self.assertEqual(prior.count(new), 1)
                    prior = prior.replace(new, old)
                self.assertEqual(sha256(prior).hexdigest(),
                                 "cc3cbe13e5b86b981725659d9d726a90a7b922c15a0dece5549f7f0982afa6fb")
                signals = b"    wire monitor_tick;\n    wire [31:0] monitor_pcm;\n"
                ports = b"        .monitor_tick(monitor_tick),\n        .monitor_pcm(monitor_pcm),\n"
                self.assertEqual(prior.count(signals), 1)
                self.assertEqual(prior.count(ports), 2)
                prior = prior.replace(signals, b"").replace(ports, b"")
                self.assertEqual(sha256(prior).hexdigest(),
                                 "79b8c24de5ef91b901d3293a06321405b18f1f632431959e034f83e2fc5a2ea0")
                field = b"        .field_number(pvr_field_number),\n"
                self.assertEqual(prior.count(field), 1)
                prior = prior.replace(field, b"")
                self.assertEqual(sha256(prior).hexdigest(),
                                 "417b8f6d892aae44566cd628eb3a83947cb8b99cc5c1af0196e07c0710df495c")
                # Undo field selection before comparing the shared PHY
                # settings to the previous native scanout.
                for new, previous in (
                    (b"    wire capture_running, pvr_vblank, field_start, capture_busy;\n"
                     b"    wire capture_suppress, capture_retry;\n    reg capture_transfer_fault;\n",
                     b"    wire capture_running, pvr_vblank;\n"),
                    (b"        .capture_interrupted(capture_hold || capture_transfer_fault ||\n"
                     b"                             (capture_busy && field_start)),\n"
                     b"        .capture_start(field_start),\n"
                     b"        .capture_suppress(capture_suppress),\n"
                     b"        .capture_retry(capture_retry),\n", b""),
                    (b"    wire capture_write_error;\n    assign field_start = previous_vblank && !pvr_vblank;",
                     b"    reg capture_transfer_fault;\n    wire capture_write_error;"),
                    (b".frame_start(field_start || capture_retry)", b".frame_start(previous_vblank && !pvr_vblank)"),
                    (b".fb_enable(pvr_fb_read_control[0] && !capture_suppress)", b".fb_enable(pvr_fb_read_control[0])"),
                    (b".capture_busy(capture_busy)", b".capture_busy()"),
                ):
                    self.assertEqual(prior.count(new), 1)
                    prior = prior.replace(new, previous)
                self.assertEqual(sha256(prior).hexdigest(),
                                 "541caba7244a5ed8548214cb97917e288cca0346788185c78838503f6f9562f1")
                self.assertEqual(sha256(prior.replace(waits, b"")).hexdigest(),
                                 "825d27fa43f403d7700e42ca36e8010d3c23f17665c15a5d14469b65cdeaf7e6")
                with self.assertRaisesRegex(ValueError, "wave SDRAM timing changed"):
                    wrapper.write_bytes(original.replace(b".T_RP_PS(22500)", b".T_RP_PS(18000)"))
                    managed.verify_wet_wip_inputs(project, sealed_fields if project == sealed else fields)
                wrapper.write_bytes(original)
                signoff.verify_reviewed_source(project, "golden_top.v",
                                               "e2a99e3e6664d6f22450f74503fea93834572d76d32fb2a4abc92bc8ac993123")
                # Quartus makes the audio PLL's file after staging.
                self.assertFalse((project / "dreamcast/av_pll.ip").exists())
            receipt = json.loads((stub.parent / "inputs.json").read_text())["dreamcast"]
            sealed_receipt = json.loads((sealed.parent / "inputs.json").read_text())["dreamcast"]
            for data, stock in ((receipt, sealed_receipt), (receipt["board_inputs"], sealed_receipt["board_inputs"])):
                self.assertEqual(data[KEY], POLICY)
                self.assertNotIn(KEY, stock)
            changed = {name for name, digest in receipt["board_inputs"]["source_sha256"].items()
                       if sealed_receipt["board_inputs"]["source_sha256"][name] != digest}
            self.assertEqual(changed, {build.PROJECT + ".qsf"})
            # Neither record admits the other selection's staged project.
            for project, other in ((stub, sealed_fields), (sealed, fields)):
                with self.assertRaisesRegex(ValueError, "serial stub|staging identity"):
                    managed.verify_wet_wip_inputs(project, other)

    @unittest.skipUnless(shutil.which("verilator"), "needs Verilator to preprocess the serial sources")
    def test_macro_removes_the_serial_engines(self):
        text = preprocessed
        macro = MACRO.partition("VERILOG_MACRO ")[2].partition("=")[0]
        stub = "\n".join(line for name in SERIAL for line in text(name, macro))
        for removed in ("fifo [", "serial_async", "baud_count", "status_seen", "overrun", "sync_",
                        "serial_grant", "serial_dma_owner", "serial_request(serial_request", "dma_access",
                        "dma_request", "rxd(", "rx_sync"):
            self.assertNotIn(removed, stub)
        for kept in ("module fes_sh7091_sci", "module fes_sh7091_scif", ".serial_request(4'b0)",
                     "assign irq = {control[7], 3'b000};", "assign irq = {control[2], control[7], 2'b00};",
                     "rdata[6:5] <= 2'b11;", "{7'b1000010, multiprocessor_bit}", "assign dma_ready = dma_ext_ready;"):
            self.assertIn(kept, stub)
        self.assertEqual(text(SERIAL[3], macro), [])


if __name__ == "__main__":
    unittest.main()
