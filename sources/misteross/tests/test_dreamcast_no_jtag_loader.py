"""The opt-in wet variant whose HPS boot stager is the loader's only host."""

from contextlib import ExitStack, nullcontext, redirect_stderr, redirect_stdout
from hashlib import sha256
from io import StringIO
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

from boards.de25nano.dreamcast import build

# managed.py is also invoked as a script by the board Makefile.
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

signoff = managed.signoff
city = managed.holly_city
ARCHIVE = Path(os.environ.get("FES_DE25_VENDOR_ARCHIVE",
                              "/data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip"))
OPTS = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
WET = ["--wet-wip-profile", managed.WET_WIP_PROFILE]
FLAG = "--no-jtag-loader"
WET_SYSTEM = dict(board_loader=True, board_gdrom=True, menu_controller=True, hps_boot=True, native_aica=True,
                  aica_sdram=True, aica_audio=True, aica_wet_dsp=True, aica_wave_service=True)
# Staging only. The ordinary wet wrappers have AXI read lengths but no City write gather.
# Key each pair (board top, guest system) by the presence of the JTAG master.
WET_WRAPPERS = {
    True: ("daf302e6d1afa3059fea58ab8721e1df4191531c848a1b4ee89d84939585c5d7",
           "4dc6f3e3ee2d5ee458f3a151655646dc5926c57871ce71847959e2d12b9a44bd"),
    False: ("49e154d9c0cfb9cfc70afd033bfa789e0255e877cf85c4d0f371c636a5690925",
            "8b56dcbb60bff909a43459f8c76399349d90ab4b5a91078155c13b2789f21c4c"),
}


def records(*, city_renderer=True):
    scanout = Mock()
    abi = managed.menu.ABI
    scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
    version = "Version 26.3.0 Build 114 fixture sha256:"
    tools = {name: version + h * 64 for name, h in
             (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
    flags = {key: True for key in managed.WET_WIP_FLAGS}

    def record(**overrides):
        return managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40, tools,
                                    {"toolchain": "quartus"}, managed.wet_wip_seed(overrides.get("playable")),
                                    **(flags | overrides))
    wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "pfg_native_identity": version + "2" * 64,
           "city_renderer": city_renderer, "city_preserve_ta_reset": city_renderer}
    return record, wet, flags


class DreamcastNoJtagLoaderTests(unittest.TestCase):
    def test_flag_is_opt_in_and_only_joins_the_fixed_wet_profile(self):
        for action in ("project", "synth", "build"):
            self.assertFalse(managed.parse_args([action, *OPTS, *WET]).no_jtag_loader)
            selected = managed.parse_args([action, *OPTS, *WET, FLAG])
            self.assertTrue(selected.no_jtag_loader)
            self.assertEqual(selected.package, action == "build")
            self.assertEqual(selected.seed, managed.WET_WIP_SEED)
        selected = managed.parse_args(["build", *OPTS, *WET, "--holly-city", "--city-preserve-ta-reset", FLAG])
        self.assertTrue(selected.no_jtag_loader and selected.holly_city and selected.city_preserve_ta_reset)
        for extra in ([], ["--wip"], ["--wip", "--native-aica", "--aica-sdram", "--aica-audio"]):
            with self.subTest(extra=extra), redirect_stderr(StringIO()) as stderr:
                with self.assertRaises(SystemExit) as stopped:
                    managed.parse_args(["project", *OPTS, *extra, FLAG])
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn("--no-jtag-loader requires --wet-wip-profile", stderr.getvalue())
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            managed.build(SimpleNamespace(no_jtag_loader=True, wet_wip_profile=None), None, None, None)
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            managed.prepare(None, None, None, None, 1, wip=True, gdrom=True, jtag_loader=False)
        with self.assertRaisesRegex(ValueError, "wet managed HPS boot profile"):
            build.prepare(None, managed=True, board_gdrom=True, hps_boot=True, jtag_loader=False)
        with self.assertRaisesRegex(ValueError, "Only the HPS boot aperture"):
            build.prepare_system(None, board_loader=True, board_gdrom=True, jtag_loader=False)

    def test_reset_constraints_drop_only_the_jtag_controller(self):
        self.assertEqual(managed.reset_sdcs(), managed.RESET_SDCS)
        self.assertEqual(managed.reset_sdcs(jtag_loader=False), managed.RESET_SDCS[:1])
        self.assertNotIn("loader_jtag", managed.RESET_SDCS[0])
        self.assertIn("loader_jtag", managed.RESET_SDCS[1])

    def test_wrapper_gives_the_stager_the_loader_bus(self):
        with tempfile.TemporaryDirectory() as temp:
            stock, direct = Path(temp, "stock"), Path(temp, "direct")
            for directory, options in ((stock, {}), (direct, {"jtag_loader": False})):
                directory.mkdir()
                _, extras = build.prepare_system(directory, build.GDROM_RTC, **WET_SYSTEM, **options)
                self.assertEqual(any(name.startswith("host_") for name in extras), directory is stock)
            name = build.SYSTEM + ".sv"
            self.assertEqual(sha256((stock / name).read_bytes()).hexdigest(), WET_WRAPPERS[True][1])
            self.assertEqual(sha256((direct / name).read_bytes()).hexdigest(), WET_WRAPPERS[False][1])
            traced = Path(temp, "traced")
            traced.mkdir()
            build.prepare_system(traced, build.GDROM_RTC, **WET_SYSTEM, jtag_loader=False, marvel_trace=True)
            self.assertEqual(sha256((traced / name).read_bytes()).hexdigest(),
                             "9b57008bcd2341145c16fdc1bdbc4808b8b99d81552954b7c092f93368ca5a03")
            self.assertNotIn(b".trace_gather_b(", (traced / name).read_bytes())
            self.assertEqual(sha256((build.HERE / "build.py").read_bytes()).hexdigest(),
                             city.BURST_CPU_HDMI_SOURCES[city.BOARD + "build.py"])
            self.assertNotIn(b"polygon_read", (direct / name).read_bytes())
            self.assertIn(b"polygon_read", (traced / name).read_bytes())
            text = (direct / name).read_text()
            for line in ("    assign boot_host_address = hps_boot_addr;\n",
                         "    assign boot_host_writedata = hps_boot_data;\n",
                         "    assign boot_host_byteenable = 4'hf;\n",
                         "    assign boot_host_read = hps_boot_read;\n",
                         "    assign boot_host_write = hps_boot_write;\n",
                         "        .loader_busy(running)\n",
                         "        .host_read(boot_host_read),\n"):
                self.assertEqual(text.count(line), 1, line)
            # Only instance port names and the internal boot_host bus remain.
            self.assertNotRegex(text, r"(?<![.\w])host_\w+")
            self.assertRegex((stock / name).read_text(), r"(?<![.\w])host_\w+")

    def test_record_is_distinct_and_never_admits_a_package(self):
        record, wet, _ = records()
        sealed, variant = json.loads(record(**wet)), record(**wet, jtag_loader=False)
        fields = json.loads(variant)
        self.assertNotIn(managed.LOADER_HOST_KEY, sealed["parameters"])
        self.assertEqual(sealed["parameters"] | {managed.LOADER_HOST_KEY: managed.LOADER_HOST_HPS_ONLY},
                         fields["parameters"])
        self.assertNotEqual(sealed["identities"]["design"], fields["identities"]["design"])
        self.assertNotEqual(managed.build_identity(record(**wet)), managed.build_identity(variant))
        self.assertFalse(signoff.record_hps_only_loader(sealed))
        self.assertTrue(signoff.record_hps_only_loader(fields))
        self.assertTrue(signoff.record_wet_profile(fields))
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            record(jtag_loader=False)
        for parameters in (fields["parameters"] | {managed.LOADER_HOST_KEY: "other"},
                           {k: v for k, v in fields["parameters"].items() if k != managed.WET_WIP_KEY}):
            with self.subTest(parameters=sorted(parameters)[:1]), \
                    self.assertRaisesRegex(ValueError, "unknown loader host selection"):
                signoff.record_hps_only_loader(fields | {"parameters": parameters})
        with self.assertRaisesRegex(ValueError, "no fitted signoff"):
            managed.package_manifest(variant, None, wip=True, live_video=True)
        with self.assertRaisesRegex(ValueError, "no fitted signoff"):
            signoff.require_wet_admission(fields, {"package_timing_admission": True}, None, wip=True, live_video=True)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp, "result/managed")
            directory.mkdir(parents=True)
            (directory.parent / "build-inputs.json").write_bytes(variant)
            with patch.object(signoff.a, "managed_dreamcast", return_value=True), \
                    self.assertRaisesRegex(ValueError, "no fitted signoff"):
                signoff.bindings(directory)

    def test_exact_combined_admission_still_checks_sources_payload_and_hps(self):
        record, wet, _ = records()
        raw = record(**wet, lean_telemetry=True, jtag_loader=False)
        fields = json.loads(raw)
        routes = signoff.wet_routes_signoff
        with tempfile.TemporaryDirectory() as d, ExitStack() as stack:
            payload = Path(d, "core.rbf")
            payload.write_bytes(b"combined")
            fit, rbf = sha256(raw).hexdigest(), sha256(payload.read_bytes()).hexdigest()
            stack.enter_context(patch.object(routes, "COMBINED_RECORD", fit))
            stack.enter_context(patch.object(routes, "COMBINED_RBF", rbf))
            compiled = city.fitted_source_hashes(fields["source_inputs"])
            compiled["dreamcast/" + city.SYSTEM_RTL] = city.HPS_ONLY_SYSTEM_SHA256
            seal = {"record_sha256": fit, "payload_sha256": rbf, "city_compiled_sha256": compiled,
                    "proof_policies": {n: h.POLICY for n, h in signoff.wet_review_jobs().items()}}
            timing = {"package_timing_admission": True,
                      "async_input_review": {"dreamcast_sidecar_review": {"wet_fit": seal}}}

            def admit():
                digest = sha256(json.dumps(timing, sort_keys=True, separators=(",", ":")).encode()).hexdigest()
                with patch.object(signoff, "COMBINED_TIMING", digest):
                    return signoff.require_wet_admission(fields, timing, payload, wip=True, live_video=True)

            with self.assertRaisesRegex(ValueError, "missing fitted receipt"):
                admit()
            with patch.object(signoff.wet_hps_compat, "verify_payload") as verify:
                self.assertIs(admit(), True)
                verify.assert_called_once_with(None, raw, payload)
                with self.assertRaisesRegex(ValueError, "report or payload"):
                    signoff.require_wet_admission(fields, timing, payload, wip=True, live_video=True)
                payload.write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "report or payload"):
                    admit()
                payload.write_bytes(b"combined")
                compiled["dreamcast/" + city.SYSTEM_RTL] = city.SYSTEM_SHA256
                with self.assertRaisesRegex(ValueError, "City Escape fitted sources"):
                    admit()

    def test_lean_city_with_hps_only_loader(self):
        record, wet, _ = records()
        identities = set()
        for lean in (False, True):
            for jtag in (False, True):
                raw = record(**wet, lean_telemetry=lean, jtag_loader=jtag)
                fields = json.loads(raw)
                identities.add(managed.build_identity(raw))
                self.assertEqual(signoff.record_hps_only_loader(fields), not jtag)
                self.assertEqual(build.LEAN_TELEMETRY_KEY in fields["parameters"], lean)
                self.assertTrue(signoff.record_audio(fields))
                if lean != (not jtag):
                    with self.assertRaisesRegex(ValueError, "no fitted"):
                        signoff.combined_area_record(fields)
                else:
                    self.assertEqual(signoff.combined_area_record(fields), lean)
                if lean and not jtag:
                    self.assertIs(city.soul_combat_sources(fields["source_inputs"]), city.BURST_CPU_HDMI_SOURCES)
                    expected = city.board_source_hashes(fields["source_inputs"], hps_only_loader=True)
                    self.assertEqual(expected[city.SYSTEM_RTL], city.BURST_SYSTEM_SHA256)
                    modified = dict(fields["parameters"], **{build.LEAN_TELEMETRY_KEY: "unknown"})
                    with self.assertRaisesRegex(ValueError, "no fitted"):
                        signoff.combined_area_record(dict(fields, parameters=modified))
                    with self.assertRaisesRegex(ValueError, "HPS-only loader variant has no fitted signoff"):
                        managed.package_manifest(raw, None, wip=True, live_video=True)
        self.assertEqual(len(identities), 4)

    def test_fit_stops_before_the_fitted_reviews_and_package(self):
        args = managed.parse_args(["build", *OPTS, *WET, "--holly-city", "--city-preserve-ta-reset", FLAG])
        record = b'{"parameters":{},"source_inputs":{}}'
        timing = {"all_reported_timing_pass": True, "timing_checks": [
            {"clock": f"dreamcast_guest|fabric_pll|machine_pll_outclk{index}", "type": kind}
            for index in (0, 1) for kind in ("Setup", "Hold")] + [
            {"clock": "DRAM_CLK", "type": kind} for kind in ("Setup", "Hold")]}
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp) / "output"
            local = output / "project/dreamcast"
            local.mkdir(parents=True)
            (local.parent / "golden_top.qsf").write_bytes(b"fixture QSF\n")
            (output / "inputs.json").write_text(json.dumps(
                {"dreamcast": {"icache_validity_build_id": managed.build_identity(record)}}))
            scanout = Mock()
            hps = SimpleNamespace(run_logged=Mock(), digest=Mock(return_value="b" * 64))
            pfg = {"launcher": "1" * 64, "native": "2" * 64}
            fixed = (
                (managed.menu, "require_clean_source", ("repo", "1" * 40)),
                (managed.dreamcast, "quartus_lease", nullcontext()),
                (managed.menu, "controlled_environment", nullcontext()),
                (managed.menu, "authenticate_tools", (
                    {"quartus": Path("/tools/quartus"), "qsys": "/tools/qsys", "pfg": "/tools/pfg"},
                    {"quartus": "version sha256:" + "0" * 64, "pfg": "version sha256:" + "1" * 64})),
                (signoff.wet_hps_compat, "pfg_digests", pfg),
                (managed.menu, "execution_environment", {}), (managed.menu, "execution_inputs", {}),
                (managed.menu, "timing_evidence", timing),
                (managed, "verify_holly_reciprocal_inputs", {}), (managed, "verify_mmu_cam_inputs", None),
                (managed, "verify_icache_validity_inputs", None), (managed, "verify_gdrom_copy_publish_inputs", {}),
                (managed.holly_city, "verify_generated_ip", {}), (managed, "verify_gdrom_route", None),
            )
            with ExitStack() as stack, redirect_stdout(StringIO()) as stdout, \
                    patch.object(managed, "ROOT", Path(temp)):
                for owner, name, value in fixed:
                    stack.enter_context(patch.object(owner, name, return_value=value))
                make_record = stack.enter_context(patch.object(managed, "build_record", return_value=record))
                stage = stack.enter_context(patch.object(
                    managed, "prepare", return_value=(scanout, output, None, hps, None, local)))
                make_ip = stack.enter_context(patch.object(managed.dreamcast, "make_ip"))
                wet_inputs = stack.enter_context(patch.object(managed, "verify_wet_wip_inputs"))
                sources = stack.enter_context(patch.object(signoff, "verify_project_sources"))
                review = stack.enter_context(patch.object(managed.menu.async_inputs, "collect"))
                sidecar = stack.enter_context(patch.object(signoff, "collect"))
                export = stack.enter_context(patch.object(managed, "export_package"))
                managed.build(args, scanout, Path("vendor.zip"), output)
                self.assertIs(make_record.call_args.kwargs["jtag_loader"], False)
                self.assertIs(stage.call_args.kwargs["jtag_loader"], False)
                self.assertIs(sources.call_args.kwargs["jtag_loader"], False)
                self.assertIs(make_ip.call_args.kwargs["jtag_loader"], False)
                for call in (scanout.generate, scanout.compile_project):
                    self.assertEqual(call.call_args.kwargs["extra_reset_sdcs"], managed.RESET_SDCS[:1])
                self.assertEqual(wet_inputs.call_count, 3)
                self.assertTrue((output / "timing.json").is_file())
                self.assertIn("no fitted signoff and exports no package", stdout.getvalue())
                for skipped in (review, sidecar, export):
                    skipped.assert_not_called()
                # The same fit still fails on its timing before the measurement notice.
                timing["all_reported_timing_pass"] = False
                with self.assertRaisesRegex(ValueError, "did not meet the clock targets"):
                    managed.build(args, scanout, Path("vendor.zip"), output)

    @unittest.skipUnless(ARCHIVE.is_file(), "needs the locked DE25 vendor archive")
    def test_staged_project_has_no_jtag_loader_inputs(self):
        # Compare the loader on an otherwise identical wet project. Burst City
        # requires the HPS-only loader and has no JTAG counterpart.
        record, wet, flags = records(city_renderer=False)
        stage = {key: True for key in ("gdrom", "live_video", "wip", "native_aica", "aica_sdram", "aica_audio",
                                       "aica_wet_dsp", "aica_wave_service", "mmu_cam_m20k", "icache_validity_tdp",
                                       "holly_stream_reciprocal", "holly_gouraud_reciprocal")}
        self.assertEqual(set(stage), set(flags))
        scanout = managed.menu.scanout(managed.ROOT)
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=managed.ROOT, text=True).strip()
        review = dict(gdrom=True, live_video=True, wip=True, native_aica=True, aica_sdram=True, aica_audio=True,
                      wet=True)
        wrappers = (build.PROJECT + ".sv", city.SYSTEM_RTL)
        reviewed = signoff.reviewed_sources(**review)
        with tempfile.TemporaryDirectory() as temp:
            projects = {}
            for name, options in (("sealed", {}), ("variant", {"jtag_loader": False})):
                fields = json.loads(record(**wet, **options))
                identity = managed.build_identity(record(**wet, **options))
                # A wet fit stages its identity as managed.build does.
                local = managed.prepare(scanout, Path(temp, name), ARCHIVE, revision, 4,
                                        icache_validity_build_id=identity, holly_gouraud_build_id=identity,
                                        wet_wip_profile=wet["wet_wip_profile"], **stage, **options)[-1]
                projects[name] = local.parent, fields
                managed.verify_wet_wip_inputs(local.parent, fields)
                managed.verify_holly_reciprocal_inputs(local.parent, fields)
                managed.verify_mmu_cam_inputs(local.parent, fields)
                jtag = options.get("jtag_loader", True)
                for file, digest in zip(wrappers, WET_WRAPPERS[jtag], strict=True):
                    signoff.verify_reviewed_source(local.parent, "dreamcast/" + file, digest)
                signoff.verify_reviewed_source(local.parent, "golden_top.v", reviewed["golden_top.v"])
                signoff.verify_reviewed_source(local.parent, "dreamcast/fes_holly_texture_cache.sv",
                                               city.BURST_RTL[city.HOLLY + "fes_holly_texture_cache.sv"])
                signoff.verify_audio_sources(local.parent, fields["source_inputs"], wet_parameters=fields["parameters"])
                # The older package review cannot authorize either new board top.
                with self.assertRaisesRegex(ValueError, "reviewed compiled source changed: dreamcast/de25nano_dreamcast"):
                    signoff.verify_project_sources(local.parent, source_inputs=fields["source_inputs"], **review, **options)
            (sealed, sealed_fields), (variant, fields) = projects["sealed"], projects["variant"]
            qsf, sealed_qsf = ((project / "golden_top.qsf").read_text().splitlines() for project in (variant, sealed))
            jtag_sdc = "set_global_assignment -name SDC_FILE jtag.sdc"
            loader_ip = "set_global_assignment -name IP_FILE dreamcast/" + build.LOADER_IP
            self.assertEqual([line for line in sealed_qsf if line not in qsf], [loader_ip, jtag_sdc])
            self.assertEqual([line for line in qsf if line not in sealed_qsf], [])
            self.assertFalse(any("loader_jtag" in line for line in qsf))
            local = variant / "dreamcast"
            self.assertFalse((local / "loader-jtag.tcl").exists())
            self.assertTrue((sealed / "dreamcast/loader-jtag.tcl").is_file())
            self.assertEqual((local / build.LPDDR4B.SCRIPT).read_bytes(),
                             (sealed / "dreamcast" / build.LPDDR4B.SCRIPT).read_bytes())
            top = (local / (build.PROJECT + ".sv")).read_text()
            self.assertNotIn("host_", top)
            self.assertNotIn(".loader_", top)
            self.assertIn(".guest_length(axi_arlen)", top)
            # The managed shell around the sidecar does not change.
            self.assertEqual((variant / "golden_top.v").read_bytes(), (sealed / "golden_top.v").read_bytes())
            receipt = json.loads((variant.parent / "inputs.json").read_text())["dreamcast"]
            sealed_receipt = json.loads((sealed.parent / "inputs.json").read_text())["dreamcast"]
            for data, stock in ((receipt, sealed_receipt), (receipt["board_inputs"], sealed_receipt["board_inputs"])):
                self.assertEqual(data[managed.LOADER_HOST_KEY], managed.LOADER_HOST_HPS_ONLY)
                self.assertNotIn(managed.LOADER_HOST_KEY, stock)
            self.assertNotIn("loader-jtag.tcl", receipt["board_inputs"]["source_sha256"])
            self.assertIn("loader-jtag.tcl", sealed_receipt["board_inputs"]["source_sha256"])
            self.assertIn("no fabric JTAG loader", receipt["host_access"])
            self.assertEqual(sealed_receipt["host_access"], "separate JTAG loader; managed HPS initiators unchanged")
            # Neither record admits the other selection's staged project.
            for project, other in ((variant, sealed_fields), (sealed, fields)):
                with self.subTest(project=project.parent.parent.parent.parent.name), \
                        self.assertRaisesRegex(ValueError, "loader host|staging identity"):
                    managed.verify_loader_host(
                        project, other, json.loads((project.parent / "inputs.json").read_text())["dreamcast"],
                        (project / "golden_top.qsf").read_text())
            for project, other_host in ((variant, True), (sealed, False)):
                for file, digest in zip(wrappers, WET_WRAPPERS[other_host], strict=True):
                    with self.assertRaisesRegex(ValueError, "reviewed compiled source changed"):
                        signoff.verify_reviewed_source(project, "dreamcast/" + file, digest)
            # A JTAG constraint or master added back to the variant is refused.
            path = variant / "golden_top.qsf"
            staged = path.read_text()
            for added in (jtag_sdc, "set_global_assignment -name IP_FILE dreamcast/ip/dreamcast_emif_b/"
                                    "dreamcast_emif_b_loader_jtag.ip"):
                with self.subTest(added=added), self.assertRaisesRegex(ValueError, "selected loader host"):
                    managed.verify_loader_host(variant, fields, receipt, staged + added + "\n")
            (local / "loader-jtag.tcl").write_text("add_component loader_jtag\n")
            with self.assertRaisesRegex(ValueError, "selected loader host"):
                managed.verify_loader_host(variant, fields, receipt, staged)

    @unittest.skipUnless(ARCHIVE.is_file(), "needs the locked DE25 vendor archive")
    def test_burst_city_cannot_stage_the_previous_full_mmu_loader_pair(self):
        record, wet, flags = records()
        scanout = managed.menu.scanout(managed.ROOT)
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=managed.ROOT, text=True).strip()
        for jtag in (True, False):
            with self.subTest(jtag=jtag), tempfile.TemporaryDirectory() as temp:
                identity = managed.build_identity(record(**wet, jtag_loader=jtag))
                with self.assertRaisesRegex(ValueError, "burst City renderer requires the CPU HDMI MMU-off profile"):
                    managed.prepare(scanout, Path(temp, "project"), ARCHIVE, revision, 4,
                                    icache_validity_build_id=identity, holly_gouraud_build_id=identity,
                                    wet_wip_profile=wet["wet_wip_profile"], city_renderer=True,
                                    city_preserve_ta_reset=True, jtag_loader=jtag, **flags)


if __name__ == "__main__":
    unittest.main()
