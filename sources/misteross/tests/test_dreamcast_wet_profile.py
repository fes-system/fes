"""Managed wet DSP selection and staging without vendor or game inputs."""

from contextlib import nullcontext, redirect_stderr
from hashlib import sha256
from io import StringIO
import json
import re
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from zipfile import ZipFile

from dreamcast_historical_sources import COPY_PUBLISH, fitted_source

from boards.de25nano.dreamcast import build
from boards.de25nano.display import build as display
from scripts.input_identity import (
    DESIGN_V2, DREAMCAST_WET_REVIEW_INPUTS, DREAMCAST_WET_REVIEW_ROLE_KEY, DREAMCAST_WET_REVIEW_ROLE_V1,
    with_identities,
)


# managed.py is also invoked as a script by the board Makefile. Restore
# only its script alias, leaving dependency imports shared by the suite.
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


WET_SOURCES = {
    "aica_dsp_regs.sv", "aica_wet_pcm.sv", "banked_dsp.sv", "fes_aica_attack_divide.sv",
    "fes_aica_boot_wet.sv", "mixs_epoch_ram.sv", "observed_aica_dsp.sv", "wet_voice_mixer.sv",
}
WET_POLICY = "dreamcast_aica_wet_dsp"


class DreamcastWetProfileTests(unittest.TestCase):
    def test_cdda_fifo_is_clocked_only_by_an_enabled_native_mixer(self):
        for native, audio, wet in ((False, False, False), (True, False, False),
                                   (True, True, False), (True, True, True)):
            with self.subTest(native=native, audio=audio, wet=wet), tempfile.TemporaryDirectory() as temp:
                tree = Path(temp)
                build.prepare_system(tree, board_loader=True, board_gdrom=True, hps_boot=True,
                                     native_aica=native, aica_sdram=native, aica_audio=audio,
                                     aica_wet_dsp=wet, aica_wave_service=wet)
                rtl = (tree / (build.SYSTEM + ".sv")).read_text()
                self.assertIn(f".cdda_enabled(1'b{int(audio)})", rtl)
                for port in ("cdda_sample", "cdda_tick"):
                    self.assertEqual(rtl.count(f".{port}({port})"), 2 if audio else 0)
                if not audio:
                    self.assertIn(".cdda_tick(1'b0)", rtl)
                    if native:
                        self.assertIn(".cdda_sample(32'b0)", rtl)

    def test_fixed_wet_wip_profile_selects_only_the_routed_combination(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        fixed = ["--wet-wip-profile", managed.WET_WIP_PROFILE]
        for action in ("project", "synth", "build"):
            selected = managed.parse_args([action, *opts, *fixed])
            self.assertEqual(selected.seed, 4)
            self.assertEqual(selected.package, action == "build")
            self.assertTrue(all(getattr(selected, flag) for flag in managed.WET_WIP_FLAGS))
            self.assertFalse(any(getattr(selected, flag, False) for flag in managed.WET_WIP_EXCLUDED))
        city = managed.parse_args(["build", *opts, *fixed, "--holly-city", "--city-preserve-ta-reset"])
        self.assertTrue(city.package and city.holly_city and city.city_preserve_ta_reset)
        with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
            managed.parse_args(["build", *opts, "--wip", "--holly-city"])
        stock = managed.parse_args(["project", *opts, "--wip"])
        self.assertEqual(stock.seed, 1)
        self.assertIsNone(stock.wet_wip_profile)
        self.assertFalse(stock.aica_wet_dsp)
        for action, extra in (("build", ["--aica-wet-dsp"]), ("synth", ["--package"]), ("project", ["--seed", "5"]),
                              ("synth", ["--aica-live-trace-ram"]), ("synth", ["--mmu-cam-m20k"]),
                              ("project", ["--gdrom-copy-publish"]), ("synth", ["--aica-audio"]),
                              ("project", ["--gapc-diagnostic"])):
            with self.subTest(action=action, extra=extra), redirect_stderr(StringIO()) as stderr:
                with self.assertRaises(SystemExit) as stopped:
                    managed.parse_args([action, *opts, *fixed, *extra])
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn("cannot be combined", stderr.getvalue())

    def test_fixed_wet_wip_profile_is_distinct_and_requires_exact_fitted_package_admission(self):
        scanout = Mock()
        abi = managed.menu.ABI
        scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
        version = "Version 26.3.0 Build 114 fixture sha256:"
        tools = {name: version + h * 64 for name, h in
                 (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
        native = version + "2" * 64
        flags = {key: True for key in managed.WET_WIP_FLAGS}

        def record(**overrides):
            return managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40,
                                        tools, {"toolchain": "quartus"}, 4, **(flags | overrides))

        baseline = json.loads(record())
        wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "pfg_native_identity": native}
        request = record(**wet)
        fixed = json.loads(request)
        self.assertEqual(baseline["tools"], tools)
        self.assertEqual(fixed["tools"], tools | {"pfg_native": native})
        self.assertEqual(baseline["source_inputs"], fixed["source_inputs"])
        self.assertEqual({k: v for k, v in baseline["parameters"].items()
                          if k != "minimal_scanout_cdc_review_policy"} | {
            managed.WET_WIP_KEY: managed.WET_WIP_PROFILE,
            "optimization_technique": "AREA",
            "dreamcast_hps_io_compatibility": managed.signoff.wet_hps_compat.POLICY,
            DREAMCAST_WET_REVIEW_ROLE_KEY: DREAMCAST_WET_REVIEW_ROLE_V1,
        }, fixed["parameters"])
        self.assertIs(baseline["parameters"]["minimal_scanout"], True)
        self.assertEqual(baseline["parameters"]["minimal_scanout_cdc_review_policy"],
                         managed.menu.min_scanout_findings.POLICY)
        self.assertIs(fixed["parameters"]["minimal_scanout"], True)
        self.assertNotIn("minimal_scanout_cdc_review_policy", fixed["parameters"])
        self.assertNotIn("dreamcast_response_fifo", fixed["parameters"])
        self.assertNotIn(DREAMCAST_WET_REVIEW_ROLE_KEY, baseline["parameters"])
        self.assertTrue(DREAMCAST_WET_REVIEW_INPUTS <= fixed["source_inputs"].keys())
        self.assertNotEqual(baseline["identities"]["design"], fixed["identities"]["design"])
        for bad in (
            {k: v for k, v in fixed["parameters"].items() if k != "minimal_scanout"},
            fixed["parameters"] | {"dreamcast_response_fifo": "dreamcast-scanout-response-m20k-v1"},
        ):
            with self.subTest(bad=sorted(bad)), self.assertRaisesRegex(ValueError, "requires minimal_scanout"):
                managed.signoff.record_wet_profile(fixed | {"parameters": bad})
        for invalid in ({"wet_wip_profile": managed.WET_WIP_PROFILE}, {"pfg_native_identity": native}):
            with self.subTest(invalid=invalid), self.assertRaisesRegex(ValueError, "requires the native PFG identity"):
                record(**invalid)
        for flag in managed.WET_WIP_FLAGS:
            with self.subTest(flag=flag), self.assertRaisesRegex(ValueError, "requires its exact"):
                record(**wet, **{flag: False})
        with self.assertRaisesRegex(ValueError, "no fitted package admission"):
            managed.package_manifest(request, None, wip=True, live_video=True)
        city_record = record(**wet, city_renderer=True, city_preserve_ta_reset=True)
        city = json.loads(city_record)
        self.assertTrue(managed.signoff.record_audio(city))
        with self.assertRaisesRegex(ValueError, "no fitted package admission"):
            managed.package_manifest(city_record, None, wip=True, live_video=True)
        for key in (managed.WET_WIP_KEY, managed.holly_city.KEY, "holly_city_sampler_sha256"):
            partial = {**city, "parameters": {k: v for k, v in city["parameters"].items() if k != key}}
            with self.subTest(key=key), self.assertRaises(ValueError):
                managed.signoff.record_wet_profile(partial)
        self.assertTrue(managed.signoff.record_audio(fixed))
        original = dict(fixed["parameters"])
        del original["optimization_technique"]
        self.assertTrue(managed.signoff.record_audio(fixed | {"parameters": original}))
        for key in (managed.WET_WIP_KEY, "seed", "optimization_technique", "sh4_mmu_cam_storage",
                    "dreamcast_audio", "linux_dma"):
            changed = fixed | {"parameters": fixed["parameters"] | {key: "unexpected"}}
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "unknown .*selection|unknown fixed"):
                managed.signoff.record_audio(changed)
        with self.assertRaisesRegex(ValueError, "requires its exact"):
            managed.build(SimpleNamespace(wet_wip_profile=managed.WET_WIP_PROFILE, seed=4,
                                          action="build", package=False, **flags), None, None, None)
        with tempfile.TemporaryDirectory() as out:
            payload = Path(out, "core.rbf")
            payload.write_bytes(b"the verified fitted payload")
            policy = {name: helper.POLICY for name, helper in managed.signoff.wet_review_jobs().items()}
            seal = {"record_sha256": sha256(request).hexdigest(), "payload_sha256": sha256(payload.read_bytes()).hexdigest(),
                    "proof_policies": policy}
            timing = {"package_timing_admission": True, "async_input_review": {"dreamcast_sidecar_review": {"wet_fit": seal}}}
            with self.assertRaisesRegex(ValueError, "missing fitted receipt"):
                managed.signoff.require_wet_admission(fixed, timing, payload, wip=True, live_video=True)
            hps = managed.signoff.wet_hps_compat
            proof = {"policy": hps.POLICY, "hps_io_hash": hps.TARGET, "quartus_version": "26.3.0 Build 114",
                     "quartus_pfg_sha256": {"launcher": "1" * 64, "native": "2" * 64},
                     "record_sha256": seal["record_sha256"], "artifacts": dict.fromkeys(hps.ARTIFACTS, "3" * 64),
                     "reports": dict.fromkeys(hps.LOGS, "4" * 64)}
            proof["artifacts"][hps.CORE] = seal["payload_sha256"]
            seal["hps_io_compatibility"] = proof
            managed.signoff.require_wet_admission(fixed, timing, payload, wip=True, live_video=True)
            city_sha = sha256(city_record).hexdigest()
            city_seal = {**seal, "record_sha256": city_sha, "hps_io_compatibility": {**proof, "record_sha256": city_sha}}
            city_timing = {"package_timing_admission": True,
                           "async_input_review": {"dreamcast_sidecar_review": {"wet_fit": city_seal}}}
            with self.assertRaisesRegex(ValueError, "City Escape fitted sources"):
                managed.signoff.require_wet_admission(city, city_timing, payload, wip=True, live_video=True)
            compiled = managed.holly_city.fitted_source_hashes(city["source_inputs"])
            city_seal["city_compiled_sha256"] = compiled.copy()
            managed.signoff.require_wet_admission(city, city_timing, payload, wip=True, live_video=True)
            for name in ("dreamcast/" + managed.holly_city.SYSTEM_RTL,
                         "dreamcast/" + next(iter(managed.holly_city.GENERATED_IP))):
                city_seal["city_compiled_sha256"] = compiled | {name: "0" * 64}
                with self.subTest(name=name), self.assertRaisesRegex(ValueError, "City Escape fitted sources"):
                    managed.signoff.require_wet_admission(city, city_timing, payload, wip=True, live_video=True)
            for field, value in (("hps_io_hash", "e" * 64), ("record_sha256", "e" * 64)):
                previous = proof[field]
                proof[field] = value
                with self.subTest(field=field), self.assertRaisesRegex(ValueError, "HPS I/O compatibility"):
                    managed.signoff.require_wet_admission(fixed, timing, payload, wip=True, live_video=True)
                proof[field] = previous
            revised_sources = fixed["source_inputs"] | {
                "boards/de25nano/dreamcast/wet_reset.py": "9" * 64,
            }
            revised = with_identities(fixed | {"source_inputs": revised_sources}, policy=DESIGN_V2)
            self.assertEqual(fixed["identities"]["design"], revised["identities"]["design"])
            with self.assertRaisesRegex(ValueError, "no fitted package admission"):
                managed.signoff.require_wet_admission(revised, timing, payload, wip=True, live_video=True)
            for name in ("record_sha256", "payload_sha256", "proof_policies"):
                old = seal.pop(name)
                with self.subTest(name=name), self.assertRaisesRegex(ValueError, "no fitted package admission"):
                    managed.signoff.require_wet_admission(fixed, timing, payload, wip=True, live_video=True)
                seal[name] = old
            payload.write_bytes(b"another fitted payload")
            with self.assertRaisesRegex(ValueError, "no fitted package admission"):
                managed.signoff.require_wet_admission(fixed, timing, payload, wip=True, live_video=True)

    def invoke(self, action, flags, error=None):
        args = ["managed.py", action, "--output", "unused-result", "--vendor-archive", "unused-vendor.zip",
                "--wip", "--native-aica", "--aica-sdram", *flags]
        with patch.object(sys, "argv", args), patch.object(managed.menu, "scanout") as scanout, \
                patch.object(managed, "build") as compile_, patch.object(managed, "prepare") as project, \
                patch.object(managed.subprocess, "check_output", return_value="1" * 40), \
                redirect_stderr(StringIO()) as stderr:
            if error is not None:
                with self.assertRaises(SystemExit) as stopped:
                    managed.main()
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn(error, stderr.getvalue())
                scanout.assert_not_called()
                compile_.assert_not_called()
                project.assert_not_called()
                return
            managed.main()
            scanout.assert_called_once_with(managed.ROOT)
            if action in {"synth", "build"}:
                compile_.assert_called_once()
                project.assert_not_called()
                selected = compile_.call_args.args[0]
                self.assertTrue(selected.aica_audio)
                self.assertEqual(selected.package, action == "build")
                self.assertTrue(selected.gdrom and selected.live_video)
                return selected.aica_wet_dsp
            project.assert_called_once()
            compile_.assert_not_called()
            self.assertTrue(project.call_args.kwargs["aica_audio"])
            self.assertTrue(project.call_args.kwargs["wip"])
            return project.call_args.kwargs["aica_wet_dsp"]

    def test_wet_fitted_copy_allows_native_report_cache_update_only(self):
        signoff = managed.signoff
        original, copy = Path("original").resolve(), Path("private").resolve()
        cache = "_compiler/golden_top/_flat/26.3.0/_all/1/report.taw.rdb"
        stable = "_compiler/partition_fit_database.qdb"
        bindings = {original: {"fit": {"compiled_database": {cache: "original", stable: "known"}}},
                    copy: {"fit": {"compiled_database": {cache: "local refresh", stable: "known"}}}}
        with patch.object(signoff, "bindings", side_effect=bindings.__getitem__):
            check = signoff.wet_copy_bindings(original, copy)
            self.assertEqual(check(original), check(copy))
            bindings[copy]["fit"]["compiled_database"][stable] = "changed fitted partition"
            with self.assertRaisesRegex(ValueError, "outside the known report caches"):
                check(copy)
            bindings[copy]["fit"]["compiled_database"][stable] = "known"
            del bindings[copy]["fit"]["compiled_database"][cache]
            with self.assertRaisesRegex(ValueError, "outside the known report caches"):
                check(copy)

    def test_gapc_only_selects_private_project_or_synthesis(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip",
                "--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        for action in ("project", "synth"):
            self.assertFalse(managed.parse_args([action, *opts]).gapc_diagnostic)
            selected = managed.parse_args([action, *opts, "--gapc-diagnostic"])
            self.assertTrue(selected.gapc_diagnostic and not selected.package)
        for action, extra in (("build", []), ("synth", ["--package"]), ("project", ["--package"])):
            with self.subTest(action=action, extra=extra), redirect_stderr(StringIO()) as stderr:
                with self.assertRaises(SystemExit) as stopped:
                    managed.parse_args([action, *opts, "--gapc-diagnostic", *extra])
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn("requires project or synth", stderr.getvalue())
        with self.assertRaisesRegex(ValueError, "GAPC is synthesis-only"):
            managed.build(SimpleNamespace(gapc_diagnostic=True, mmu_cam_m20k=False, holly_stream_reciprocal=False, action="build", package=False), None, None, None)

    def test_gapc_canonical_design_and_tool_identity(self):
        abi = managed.menu.ABI
        mmu = "cores/fes-common/rtl/sh4/" + build.MMU_CAM_RTL
        paths = {managed.RECIPE, abi, mmu, *managed.GAPC_PORT_SOURCES}
        closure = {name: sha256((managed.ROOT / name).read_bytes()).hexdigest() for name in paths}
        envelope = dict(format=2, toolchain="quartus", repository="https://github.com/DeanoC/fes",
                        revision="1"*40, source_path="sources/misteross",
                        abi_definition=abi, abi_definition_sha256=closure[abi],
                        dependencies={}, tools={"quartus": "fixture"}, parameters={})
        scanout = SimpleNamespace(capture=lambda *_, **__: {})
        with patch.object(managed.menu, "create_build_record", return_value=json.dumps(envelope)), \
                patch.object(managed.menu, "captured_source_closure", return_value=(sorted(closure), closure)):
            def select(**flags):
                return managed.build_record(scanout, envelope["repository"], envelope["revision"], {}, {}, 1,
                                            gdrom=True, live_video=True, wip=True, native_aica=True,
                                            aica_sdram=True, aica_audio=True, **flags)
            off = json.loads(select())
            explicit = json.loads(select(mmu_cam_m20k=True))
            self.assertNotEqual(explicit["identities"]["design"], off["identities"]["design"])
            self.assertEqual(explicit["identities"]["toolchain"], off["identities"]["toolchain"])
            self.assertEqual(explicit["source_inputs"], off["source_inputs"])
            self.assertEqual(explicit["parameters"]["sh4_mmu_cam_storage"], build.MMU_CAM_POLICY)

            raw = select(gapc_diagnostic=True, synthesis_entrypoint_sha256="b"*64, gapc_av_pll_sha256="d"*64)
            on = json.loads(raw)
            self.assertNotIn(managed.GAPC_RECORD_KEY, off["parameters"])
            self.assertEqual(on["parameters"][managed.GAPC_RECORD_KEY], build.GAPC_PROFILE)
            self.assertEqual(on["identities"]["design"],
                             json.loads(select(gapc_diagnostic=True, synthesis_entrypoint_sha256="c"*64, gapc_av_pll_sha256="d"*64))["identities"]["design"])
            self.assertNotEqual(on["identities"]["design"], off["identities"]["design"])
            self.assertNotEqual(on["identities"]["toolchain"],
                                json.loads(select(gapc_diagnostic=True, synthesis_entrypoint_sha256="c"*64, gapc_av_pll_sha256="d"*64))["identities"]["toolchain"])
            self.assertEqual(on["source_inputs"], off["source_inputs"])
            self.assertEqual(on["tools"]["quartus_syn"], "sha256:" + "b"*64)
            self.assertEqual(on["parameters"][managed.GAPC_AV_PLL_KEY], "d"*64)
            with self.assertRaisesRegex(ValueError, "pinned archive audio PLL digest"):
                select(gapc_diagnostic=True, synthesis_entrypoint_sha256="b"*64)
            with self.assertRaisesRegex(ValueError, "authenticated synthesis entrypoint"):
                select(gapc_diagnostic=True)
            del closure[managed.GAPC_PORT_SOURCES[0]]
            with self.assertRaisesRegex(ValueError, "source closure is incomplete"):
                select(gapc_diagnostic=True, synthesis_entrypoint_sha256="b"*64, gapc_av_pll_sha256="d"*64)
        with self.assertRaisesRegex(ValueError, "cannot export a package"):
            managed.package_manifest(raw, None, wip=True, live_video=True)
        with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
            managed.signoff.record_audio(on)

    def test_gapc_synthesis_only_runs_the_syn_entrypoint(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip",
                "--wip", "--native-aica", "--aica-sdram", "--aica-audio", "--gapc-diagnostic", "--mmu-cam-m20k", "--holly-stream-reciprocal"]
        for gouraud in (False, True):
            with self.subTest(gouraud=gouraud):
                self.check_gapc_synthesis_only(["synth", *opts,
                    *(["--holly-gouraud-reciprocal", "--gdrom-copy-publish",
                      "--aica-wave-service", "--aica-wet-dsp"] if gouraud else [])], gouraud)

    def check_gapc_synthesis_only(self, argv, gouraud):
        args = managed.parse_args(argv)
        record = b'{"parameters":{}}'
        stage_hashes = {"golden_top.qsf": "a"*64}
        digest = "b"*64
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp) / "output"
            local = output / "project/dreamcast"
            local.mkdir(parents=True)
            (local.parent / "golden_top.qsf").write_bytes(b"fixture QSF\n")
            result = local.parent / "output_files"
            result.mkdir()
            (result / "golden_top.syn.rpt").write_text("fixture")
            scanout = Mock()
            hps = SimpleNamespace(run_logged=Mock(), digest=Mock(return_value=digest))
            with patch.object(managed.menu, "require_clean_source", return_value=("repo", "1"*40)), \
                    patch.object(managed.dreamcast, "quartus_lease", return_value=nullcontext()), \
                    patch.object(managed.menu, "controlled_environment", return_value=nullcontext()), \
                    patch.object(managed.menu, "authenticate_tools",
                                 return_value=({"quartus": Path("/tools/quartus"), "qsys": "/tools/qsys"},
                                               {"quartus": "test-version"})), \
                    patch.object(managed.menu, "sha", return_value=digest), \
                    patch.object(managed, "authenticate_gapc_synthesis", return_value=digest) as auth, \
                    patch.object(managed, "gapc_audio_pll_bytes", return_value=b"locked fixture"), \
                    patch.object(managed, "gapc_presyn_files", return_value=stage_hashes), \
                    patch.object(managed.menu, "execution_environment", return_value={}), \
                    patch.object(managed.menu, "execution_inputs", return_value={}), \
                    patch.object(managed, "build_record", return_value=record) as make_record, \
                    patch.object(managed, "prepare", return_value=(scanout, output, None, hps, None, local)) as stage, \
                    patch.object(managed, "verify_holly_reciprocal_inputs", return_value=stage_hashes) as holly, \
                    patch.object(managed, "verify_mmu_cam_inputs", return_value=digest) as mmu, \
                    patch.object(managed, "verify_gdrom_copy_publish_inputs",
                                 return_value=stage_hashes if gouraud else {}) as copy_publish, \
                    patch.object(managed, "verify_gapc_synthesis_inputs", return_value=stage_hashes) as verify, \
                    patch.object(managed, "verify_gdrom_route"), patch.object(managed, "export_package") as export:
                managed.build(args, scanout, Path("vendor.zip"), output)
                self.assertEqual(make_record.call_args.kwargs["synthesis_entrypoint_sha256"], digest)
                self.assertTrue(make_record.call_args.kwargs["gapc_diagnostic"])
                self.assertTrue(make_record.call_args.kwargs["mmu_cam_m20k"])
                self.assertTrue(stage.call_args.kwargs["mmu_cam_m20k"])
                self.assertIsNone(stage.call_args.kwargs["package_build_id"])
                self.assertEqual(stage.call_args.kwargs["gapc_build_id"], managed.build_identity(record))
                self.assertEqual(stage.call_args.kwargs["holly_gouraud_build_id"],
                                 managed.build_identity(record) if gouraud else None)
                self.assertIs(make_record.call_args.kwargs["holly_gouraud_reciprocal"], gouraud)
                self.assertIs(stage.call_args.kwargs["holly_gouraud_reciprocal"], gouraud)
                self.assertIs(make_record.call_args.kwargs["gdrom_copy_publish_storage"], gouraud)
                self.assertIs(stage.call_args.kwargs["gdrom_copy_publish_storage"], gouraud)
                self.assertEqual(stage.call_args.kwargs["gdrom_copy_publish_build_id"],
                                 managed.build_identity(record) if gouraud else None)
                self.assertEqual(copy_publish.call_count, 3 if gouraud else 2)
                self.assertEqual(verify.call_count, 3)
                self.assertEqual(mmu.call_count, 3)
                self.assertEqual(holly.call_count, 3)
                self.assertTrue(make_record.call_args.kwargs["holly_stream_reciprocal"])
                self.assertTrue(stage.call_args.kwargs["holly_stream_reciprocal"])
                self.assertEqual(holly.call_args.kwargs["previous_qsf"], b"fixture QSF\n")
                synth = json.loads((output / "synthesis.json").read_text())
                self.assertEqual(synth["holly_reciprocal_compiled_sha256"], stage_hashes)
                if gouraud:
                    self.assertEqual(synth["gdrom_copy_publish_compiled_sha256"], stage_hashes)
                    self.assertEqual(set(synth["gdrom_copy_publish_qsf_phase_sha256"]),
                                     {"staged", "pre_syn", "post_syn"})
                    self.assertEqual(copy_publish.call_args.kwargs["previous_qsf"], b"fixture QSF\n")
                else:
                    self.assertNotIn("gdrom_copy_publish_compiled_sha256", synth)
                self.assertEqual(set(synth["holly_reciprocal_qsf_phase_sha256"]),
                                 {"staged", "pre_syn", "post_syn"})
                self.assertEqual(json.loads((output / "synthesis.json").read_text())["mmu_cam_input_sha256"], digest)
                self.assertEqual(auth.call_count, 3)
                self.assertEqual(verify.call_args.kwargs["previous_qsf"], b"fixture QSF\n")
                self.assertEqual([x.args[0][0] for x in hps.run_logged.call_args_list],
                                 ["/tools/qsys", Path("/tools/quartus_syn")])
                self.assertEqual(scanout.generate.call_count, 1)
                scanout.compile_project.assert_not_called()
                export.assert_not_called()
                self.assertEqual(json.loads((output / "synthesis.json").read_text())["gapc_compiled_sha256"],
                                 stage_hashes)

    def test_gapc_native_qsf_fails_closed(self):
        fixed = ["set_global_assignment -name SDC_FILE dreamcast/clocks.sdc", build.GAPC_MACRO,
                 "set_global_assignment -name SEED 4",
                 "set_global_assignment -name SYSTEMVERILOG_FILE dreamcast/gapc_roles.sv"]
        pack = lambda lines: ("\n".join(lines)+"\n").encode()
        initial = pack([managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT, *fixed])
        partial = pack([managed.GAPC_NATIVE_OLD_OPT, *fixed, *managed.GAPC_NATIVE_IP[:2]])
        expected = pack([*fixed, *managed.GAPC_NATIVE_OPT, *managed.GAPC_NATIVE_IP])
        managed.gapc_native_qsf(initial, initial)
        managed.gapc_native_qsf(initial, partial, previous=initial)
        managed.gapc_native_qsf(initial, expected, previous=partial)
        for changed in (
            expected.replace(b"SEED 4", b"SEED 5"),
            expected.replace(build.GAPC_MACRO.encode()+b"\n", b""),
            expected+b"set_global_assignment -name SDC_FILE extra.sdc\n",
            expected.replace(b"gapc_roles.sv", b"other.sv"),
            expected.replace(b"MAXIMUM EFFORT", b"HIGH EFFORT"),
            expected+managed.GAPC_NATIVE_IP[0].encode()+b"\n",
        ):
            with self.assertRaisesRegex(ValueError, "unexpected native GAPC QSF change"):
                managed.gapc_native_qsf(initial, changed)
        with self.assertRaisesRegex(ValueError, "normalization regressed"):
            managed.gapc_native_qsf(initial, partial, previous=expected)

    def test_gapc_syn_wrapper_must_match_authenticated_sha(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "quartus_syn"
            path.write_bytes(b"locked")
            path.chmod(0o755)
            sha = sha256(path.read_bytes()).hexdigest()
            identity = "locked Quartus version sha256:" + sha
            self.assertEqual(managed.authenticate_gapc_synthesis(path, identity), sha)
            path.write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "must match the pinned executable"):
                managed.authenticate_gapc_synthesis(path, identity)
            path.write_bytes(b"locked")
            path.chmod(0o644)
            with self.assertRaisesRegex(ValueError, "must match the pinned executable"):
                managed.authenticate_gapc_synthesis(path, identity)

    def test_cli_wet_is_opt_in_for_project_and_synth_only(self):
        for action in ("project", "synth"):
            with self.subTest(action=action):
                self.assertFalse(self.invoke(action, ["--aica-audio"]))
                self.assertTrue(self.invoke(action, ["--aica-audio", "--aica-wet-dsp"]))
                self.invoke(action, ["--aica-wet-dsp"], "--aica-wet-dsp requires --aica-audio")
                self.invoke(action, ["--aica-audio", "--aica-wet-dsp", "--package"],
                            "--aica-wet-dsp supports project and synthesis only")
        self.assertFalse(self.invoke("build", ["--aica-audio"]))
        self.invoke("project", ["--aica-audio", "--aica-wave-service"],
                    "--aica-wave-service requires --aica-wet-dsp")
        self.assertTrue(self.invoke("project", ["--aica-audio", "--aica-wet-dsp", "--aica-wave-service"]))
        self.invoke("build", ["--aica-audio", "--aica-wet-dsp"],
                    "--aica-wet-dsp supports project and synthesis only")

    def test_canonical_record_changes_only_wet_source_closure_and_policy(self):
        scanout = Mock()
        scanout.capture.return_value = {}
        # Exercise the real source closure. No toolchain identity, git capture
        # or fitter is needed to test the wet selector's inputs.
        def record(**kwargs):
            return json.loads(managed.build_record(
                scanout, "test-repo", "1" * 40, {}, {}, 1, gdrom=True, live_video=True,
                wip=True, native_aica=True, aica_sdram=True, **kwargs))
        with patch.object(managed.menu, "create_build_record", return_value='{"parameters":{}}'), \
                patch.object(managed, "with_identities", side_effect=lambda fields, **_: fields), \
                patch.object(managed, "encode_build_record", side_effect=json.dumps):
            silent = record()
            dry = record(aica_audio=True)
            self.assertEqual(dry, record(aica_audio=True, aica_wet_dsp=False))
            wet = record(aica_audio=True, aica_wet_dsp=True)
            service = record(aica_audio=True, aica_wet_dsp=True, aica_wave_service=True)
            self.assertEqual(service["parameters"]["dreamcast_gdrom_snapshot_storage"],
                             build.GDROM_SNAPSHOT_STORAGE)
            self.assertNotIn("dreamcast_gdrom_snapshot_storage", wet["parameters"])
            mmu_key = "sh4_mmu_cam_storage"
            mmu = "cores/fes-common/rtl/sh4/" + build.MMU_CAM_RTL
            explicit = record(aica_audio=True, aica_wet_dsp=True, aica_wave_service=True, mmu_cam_m20k=True)
            self.assertEqual(explicit["parameters"].pop(mmu_key), build.MMU_CAM_POLICY)
            self.assertEqual(service, explicit)
            rom = "cores/fes-common/rtl/holly/" + build.HOLLY_RECIPROCAL_ROM
            sampler = "cores/fes-common/rtl/holly/" + build.HOLLY_SAMPLER_RTL
            reciprocal = record(aica_audio=True, aica_wet_dsp=True, aica_wave_service=True, holly_stream_reciprocal=True)
            gouraud = build.holly_gouraud
            opts = dict(aica_audio=True, aica_wet_dsp=True, aica_wave_service=True, holly_stream_reciprocal=True)
            selected = record(**opts, holly_gouraud_reciprocal=True)
            for name in ("fes_holly_plod_setup.sv", "fes_holly_plod_qfifo.sv", "narrow_vote_pipe.sv"):
                path = "cores/fes-common/rtl/holly/" + name
                self.assertIn(path, selected["source_roots"])
                self.assertEqual(selected["source_inputs"][path], sha256((managed.ROOT / path).read_bytes()).hexdigest())
            # This live source closure has MVC telemetry. Copy-on-publish
            # remains restricted to its original committed full-mailbox source,
            # exercised through staging and post-generation checks below.
            with self.assertRaisesRegex(ValueError, "copy-on-publish source closure is incomplete or changed"):
                record(**opts, holly_gouraud_reciprocal=True, gdrom_copy_publish_storage=True)
            with self.assertRaisesRegex(ValueError, "requires the managed wave profile"):
                record(gdrom_copy_publish_storage=True)
            self.assertEqual(selected["parameters"].pop(gouraud.KEY), build.HOLLY_GOURAUD_POLICY)
            self.assertEqual(selected["parameters"].pop(gouraud.OUTPUT_KEY), gouraud.SAMPLER_SHA256)
            color = "cores/fes-common/rtl/holly/" + build.HOLLY_GOURAUD_ROM
            self.assertEqual(selected["source_inputs"].pop(color), gouraud.ROM_SHA256)
            selected["source_roots"].remove(color)
            for name in gouraud.SOURCES:
                self.assertEqual(selected["source_inputs"][managed.BOARD + "dreamcast/" + name],
                                 sha256((build.HERE / name).read_bytes()).hexdigest())
            self.assertEqual(selected, reciprocal)
            with self.assertRaisesRegex(ValueError, "requires the streaming sampler"):
                record(holly_gouraud_reciprocal=True)
            self.assertEqual(reciprocal["parameters"].pop("holly_stream_reciprocal"), build.HOLLY_RECIPROCAL_POLICY)
            self.assertEqual(reciprocal["parameters"].pop("holly_stream_reciprocal_sampler_sha256"),
                             build.holly_reciprocal.SAMPLER_SHA256)
            for name in build.holly_reciprocal.SOURCES:
                self.assertEqual(reciprocal["source_inputs"][managed.BOARD + "dreamcast/" + name],
                                 sha256((build.HERE / name).read_bytes()).hexdigest())
            self.assertEqual(reciprocal["source_inputs"].pop(rom), sha256((managed.ROOT / rom).read_bytes()).hexdigest())
            self.assertEqual(reciprocal["source_inputs"][sampler], sha256((managed.ROOT / sampler).read_bytes()).hexdigest())
            reciprocal["source_roots"].remove(rom)
            self.assertEqual(service, reciprocal)
            for profile in (silent, dry, wet, service):
                self.assertNotIn(mmu_key, profile["parameters"])
                self.assertEqual(profile["source_inputs"][mmu], sha256((managed.ROOT / mmu).read_bytes()).hexdigest())
            snapshot = build.HERE / build.GDROM_SNAPSHOT_RTL
            self.assertEqual(service["source_inputs"][str(snapshot.relative_to(managed.ROOT))],
                             sha256(snapshot.read_bytes()).hexdigest())
            with self.assertRaisesRegex(ValueError, "requires the diagnostic live AICA audio"):
                record(aica_wet_dsp=True)
        roots = {f"cores/fes-common/rtl/sh4/{source}" for source in WET_SOURCES}
        self.assertTrue(roots.isdisjoint(silent["source_inputs"]) and roots.isdisjoint(dry["source_inputs"]))
        self.assertEqual(set(wet["source_roots"]) - set(dry["source_roots"]), roots)
        self.assertEqual(wet["parameters"].pop(WET_POLICY), "experimental-g2-wet-v1")
        self.assertNotIn(WET_POLICY, silent["parameters"])
        self.assertEqual(wet["parameters"], dry["parameters"])
        for name in roots:
            self.assertEqual(wet["source_inputs"].pop(name), sha256((managed.ROOT / name).read_bytes()).hexdigest())
        self.assertEqual(wet["source_inputs"], dry["source_inputs"])

    def test_holly_reciprocal_private_selector(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        flag = "--holly-stream-reciprocal"
        self.assertFalse(managed.parse_args(["project", *opts]).holly_stream_reciprocal)
        project = managed.parse_args(["project", *opts, flag, "--wip"])
        self.assertTrue(project.holly_stream_reciprocal)
        self.assertFalse(project.package)
        audio = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        self.assertTrue(managed.parse_args(["synth", *opts, *audio, flag]).holly_stream_reciprocal)
        for args in (["build", *opts, flag], ["project", *opts, flag, "--package"],
                     ["synth", *opts, *audio, flag, "--package"]):
            with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args(args)
        with self.assertRaisesRegex(ValueError, "synthesis-only"):
            managed.build(SimpleNamespace(holly_stream_reciprocal=True, action="build", package=False), None, None, None)
        diagnostic = {"parameters": {"holly_stream_reciprocal": build.HOLLY_RECIPROCAL_POLICY}}
        with self.assertRaisesRegex(ValueError, "cannot export a package"):
            managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
        with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
            managed.signoff.record_audio(diagnostic)

    def test_gdrom_copy_publish_requires_managed_wave_and_rejects_packaging(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        wave = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio", "--aica-wet-dsp", "--aica-wave-service"]
        flag = "--gdrom-copy-publish"
        self.assertFalse(managed.parse_args(["project", *opts, *wave]).gdrom_copy_publish)
        for action in ("project", "synth"):
            args = managed.parse_args([action, *opts, *wave, flag])
            self.assertTrue(args.gdrom_copy_publish and args.gdrom and not args.package)
        for action, flags in (("project", [flag]), ("build", [*wave, flag]),
                              ("synth", [*wave, flag, "--package"]), ("project", [*wave, flag, "--package"])):
            with self.subTest(action=action, flags=flags), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args([action, *opts, *flags])
        for action, package, wave_service in (("build", False, True), ("synth", True, True), ("synth", False, False)):
            with self.assertRaisesRegex(ValueError, "requires wave synthesis"):
                managed.build(SimpleNamespace(gdrom=True, gdrom_copy_publish=True, aica_wave_service=wave_service,
                                              action=action, package=package), None, None, None)
        with self.assertRaisesRegex(ValueError, "private non-package"):
            managed.prepare(None, None, None, None, 1, gdrom=True, aica_wave_service=True,
                            gdrom_copy_publish_storage=True, package_build_id="a" * 32)
        with self.assertRaisesRegex(ValueError, "private managed wave"):
            build.prepare(None, None, managed=False, board_gdrom=True, aica_wave_service=True,
                          gdrom_copy_publish_storage=True)
        for key in build.gdrom_copy_publish.RECORD_KEYS:
            diagnostic = {"parameters": {key: "x"}}
            with self.assertRaisesRegex(ValueError, "cannot export a package"):
                managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
            with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
                managed.signoff.record_audio(diagnostic)

    def test_gdrom_copy_publish_exact_compiled_source_at_all_qsf_phases(self):
        copy = build.gdrom_copy_publish
        deps = build.GDROM_SNAPSHOT_RTL
        prefix = managed.BOARD + "dreamcast/"
        raw = fitted_source(build.HERE / copy.RTL, revision=COPY_PUBLISH)
        wrapper = fitted_source(build.HERE / deps, revision=COPY_PUBLISH)
        hash_of = lambda data: sha256(data).hexdigest()
        self.assertEqual(hash_of(raw), "e66bbd426e4b47b2a1d9f340c26531f299cdad2ccdcd408fcd62f2578e0910cf")
        derived = copy.derive(raw)
        self.assertEqual(hash_of(derived), "19cc8a2c03215de754b686d239043f5754c4ba800399e0bfbe1eff4d4197e984")
        with self.assertRaisesRegex(ValueError, "raw GD-ROM source"):
            copy.derive(raw + b"\n")

        policy = {copy.KEY: copy.POLICY}
        id_fields = {**policy, copy.OUTPUT_KEY: copy.OUTPUT_SHA256}
        src = {prefix + copy.RTL: hash_of(raw), prefix + deps: hash_of(wrapper),
               **{prefix + name: hash_of(fitted_source(build.HERE / name, revision=COPY_PUBLISH)) for name in copy.SOURCES}}
        fields = {"parameters": {**id_fields, "dreamcast_gdrom_snapshot_storage": copy.SNAPSHOT_STORAGE},
                  "source_inputs": src}
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            local_name = build.PROJECT + ".qsf"
            macros = [build.GDROM_SNAPSHOT_MACRO, copy.MACRO]
            join = lambda lines: ("\n".join(lines) + "\n").encode()
            assignments = lambda base: ["set_global_assignment -name SYSTEMVERILOG_FILE " + base + n
                                         for n in (copy.RTL, deps)]
            local_qsf = join([*macros, *assignments("")])
            sdc_assignments = [f"set_global_assignment -name SDC_FILE verified-{n}.sdc" for n in range(12)]
            combined = [*macros, *assignments("dreamcast/"), *sdc_assignments]
            staged = join([*combined, managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT])
            pre = join([*combined, *managed.GAPC_NATIVE_OPT, managed.GAPC_NATIVE_IP[0]])
            post = pre + join([managed.GAPC_NATIVE_IP[1]])
            qsf = project / "golden_top.qsf"
            receipt_path = project.parent / "inputs.json"
            receipt = {**id_fields, "gdrom_snapshot_storage": copy.SNAPSHOT_STORAGE,
                       "qsf_sha256": hash_of(staged),
                       "board_inputs": {**policy, "source_sha256": {
                           copy.RTL: hash_of(derived), deps: hash_of(wrapper), local_name: hash_of(local_qsf),
                       }}}
            receipt_path.write_text(json.dumps({"dreamcast": receipt}))
            (local / local_name).write_bytes(local_qsf)
            (local / copy.RTL).write_bytes(derived)
            (local / deps).write_bytes(wrapper)
            qsf.write_bytes(staged)
            bound = managed.verify_gdrom_copy_publish_inputs(project, fields)
            self.assertEqual(bound["dreamcast/" + copy.RTL], copy.OUTPUT_SHA256)
            self.assertEqual(bound["dreamcast/" + deps], hash_of(wrapper))
            qsf.write_bytes(pre)
            self.assertEqual(managed.verify_gdrom_copy_publish_inputs(project, fields, staged_qsf=staged), bound)
            qsf.write_bytes(post)

            def verify():
                return managed.verify_gdrom_copy_publish_inputs(
                    project, fields, staged_qsf=staged, previous_qsf=pre)

            self.assertEqual(verify(), bound)
            for original, replacement, error in (
                (copy.MACRO, "", "copy-on-publish macro"),
                (build.GDROM_SNAPSHOT_MACRO, "", "profile storage macro"),
                (sdc_assignments[0], sdc_assignments[-1], "unexpected native"),
                (assignments("dreamcast/")[0], "", "unexpected managed Dreamcast GD-ROM assignment"),
            ):
                with self.subTest(original=original):
                    qsf.write_bytes(post.replace(original.encode() + b"\n", join([replacement]) if replacement else b""))
                    with self.assertRaisesRegex(ValueError, error):
                        verify()
            qsf.write_bytes(post)
            for name, value in ((copy.RTL, derived), (deps, wrapper)):
                p = local / name
                p.write_bytes(value + b"\n")
                with self.assertRaisesRegex(ValueError, "compiled input differs"):
                    verify()
                p.unlink()
                p.symlink_to(build.HERE / name)
                with self.assertRaisesRegex(ValueError, "missing or linked"):
                    verify()
                p.unlink()
                p.write_bytes(value)
            source = prefix + copy.SOURCES[0]
            src[source] = "f" * 64
            with self.assertRaisesRegex(ValueError, "derivation differs"):
                verify()
            src[source] = hash_of((build.HERE / copy.SOURCES[0]).read_bytes())
            with self.assertRaisesRegex(ValueError, "unselected.*identity"):
                managed.verify_gdrom_copy_publish_inputs(project, {"parameters": {}, "source_inputs": src})
            receipt.pop(copy.KEY)
            receipt.pop(copy.OUTPUT_KEY)
            receipt["board_inputs"].pop(copy.KEY)
            receipt_path.write_text(json.dumps({"dreamcast": receipt}))
            disabled = {"parameters": {}, "source_inputs": src}
            with self.assertRaisesRegex(ValueError, "copy-on-publish macro"):
                managed.verify_gdrom_copy_publish_inputs(project, disabled)
            (local / local_name).write_bytes(local_qsf.replace(join([copy.MACRO]), b""))
            qsf.write_bytes(post.replace(join([copy.MACRO]), b""))
            with self.assertRaisesRegex(ValueError, "unselected.*derived GD-ROM"):
                managed.verify_gdrom_copy_publish_inputs(project, disabled)
            (local / copy.RTL).write_bytes(raw)
            self.assertEqual(managed.verify_gdrom_copy_publish_inputs(project, disabled), {})

    def test_aica_live_trace_ram_is_private_and_exact(self):
        trace = build.aica_live_trace
        flag = "--aica-live-trace-ram"
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        wave = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio", "--aica-wet-dsp", "--aica-wave-service"]
        self.assertFalse(managed.parse_args(["project", *opts, *wave]).aica_live_trace_ram)
        for action in ("project", "synth"):
            args = managed.parse_args([action, *opts, *wave, flag])
            self.assertTrue(args.aica_live_trace_ram and args.gdrom and not args.package)
        for action, flags in (("project", [flag]), ("build", [*wave, flag]),
                              ("synth", [*wave, flag, "--package"]), ("project", [*wave, flag, "--package"])):
            with self.subTest(action=action, flags=flags), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args([action, *opts, *flags])
        for key in trace.RECORD_KEYS:
            diagnostic = {"parameters": {key: "x"}}
            with self.assertRaisesRegex(ValueError, "cannot export a package"):
                managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
            with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
                managed.signoff.record_audio(diagnostic)

        raw = (build.HERE / trace.RTL).read_bytes()
        wrapper = (build.HERE / build.GDROM_SNAPSHOT_RTL).read_bytes()
        get_sha = lambda data: sha256(data).hexdigest()
        self.assertEqual(get_sha(raw), trace.RAW_SHA256)
        self.assertEqual(get_sha(trace.derive(raw)), trace.OUTPUT_SHA256)
        with self.assertRaisesRegex(ValueError, "reviewed source"):
            trace.derive(raw + b"\n")
        with self.assertRaisesRegex(ValueError, "non-package"):
            managed.prepare(None, None, None, None, 1, gdrom=True, wip=True, aica_audio=True,
                            aica_wet_dsp=True, aica_wave_service=True, aica_live_trace_ram=True,
                            package_build_id="a" * 32)
        with self.assertRaisesRegex(ValueError, "cannot export a package"):
            managed.build(SimpleNamespace(wip=True, gdrom=True, aica_audio=True, aica_wet_dsp=True,
                                          aica_wave_service=True, aica_live_trace_ram=True,
                                          action="build", package=False), None, None, None)

        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            qname = build.PROJECT + ".qsf"
            fields = {"parameters": {**trace.record_fields(), "dreamcast_gdrom_snapshot_storage": build.GDROM_SNAPSHOT_STORAGE},
                      "source_inputs": {"boards/de25nano/dreamcast/" + name: get_sha((build.HERE / name).read_bytes())
                                        for name in (trace.RTL, trace.DERIVATION, build.GDROM_SNAPSHOT_RTL)}}
            names = (trace.RTL, build.GDROM_SNAPSHOT_RTL)
            (local / trace.RTL).write_bytes(trace.derive(raw))
            (local / names[1]).write_bytes(wrapper)
            def qsf(prefix):
                return ("\n".join([build.GDROM_SNAPSHOT_MACRO,
                                   *(f"set_global_assignment -name SYSTEMVERILOG_FILE {prefix}{n}" for n in names)]) + "\n").encode()
            staged = qsf("dreamcast/") + ("\n".join((managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT)) + "\n").encode()
            pre = qsf("dreamcast/") + ("\n".join((*managed.GAPC_NATIVE_OPT, managed.GAPC_NATIVE_IP[0])) + "\n").encode()
            post = pre + (managed.GAPC_NATIVE_IP[1] + "\n").encode()
            path = project / "golden_top.qsf"
            (local / qname).write_bytes(qsf(""))
            path.write_bytes(staged)
            receipt = {"scanout": {"build_id": "a" * 32},
                       "dreamcast": {**trace.record_fields(), "gdrom_snapshot_storage": build.GDROM_SNAPSHOT_STORAGE,
                                     "qsf_sha256": get_sha(staged), "aica_live_trace_build_id": "a" * 32,
                                     "board_inputs": {**trace.record_fields(), "source_sha256": {
                                         trace.RTL: trace.OUTPUT_SHA256, names[1]: trace.WRAPPER_SHA256,
                                         qname: get_sha(qsf(""))}}}}
            receipt_path = project.parent / "inputs.json"
            receipt_path.write_text(json.dumps(receipt))
            check = lambda **kwargs: managed.verify_aica_live_trace_inputs(project, fields, **kwargs)
            self.assertEqual(check(staged_qsf=staged, build_id="a" * 32)["dreamcast/" + trace.RTL],
                             trace.OUTPUT_SHA256)
            path.write_bytes(post)
            self.assertEqual(check(staged_qsf=staged, previous_qsf=pre)["dreamcast/" + trace.RTL],
                             trace.OUTPUT_SHA256)
            with self.assertRaisesRegex(ValueError, "regressed"):
                check(staged_qsf=staged, previous_qsf=post + (managed.GAPC_NATIVE_IP[2] + "\n").encode())
            path.write_bytes(staged)
            with self.assertRaisesRegex(ValueError, "BUILD_ID"):
                check(staged_qsf=staged, build_id="b" * 32)
            with self.assertRaisesRegex(ValueError, "unselected"):
                managed.verify_aica_live_trace_inputs(project, {**fields, "parameters": {}})
            path.write_bytes(staged + b"set_global_assignment -name SYSTEMVERILOG_FILE wrong.sv\n")
            with self.assertRaisesRegex(ValueError, "QSF"):
                check(staged_qsf=staged)
            path.write_bytes(staged)
            (local / trace.RTL).write_bytes(raw)
            with self.assertRaisesRegex(ValueError, "compiled input"):
                check(staged_qsf=staged)

    def test_holly_gouraud_is_private_and_requires_stream(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        flags = ["--holly-stream-reciprocal", "--holly-gouraud-reciprocal"]
        audio = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        self.assertFalse(managed.parse_args(["project", *opts, flags[0]]).holly_gouraud_reciprocal)
        self.assertTrue(managed.parse_args(["project", *opts, *flags]).holly_gouraud_reciprocal)
        self.assertTrue(managed.parse_args(["synth", *opts, *audio, *flags]).holly_gouraud_reciprocal)
        for args in (["project", flags[1]], ["build", *flags],
                     ["project", *flags, "--package"], ["synth", *audio, *flags, "--package"]):
            with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args([*args, *opts])
        for action, package, stream in (("build", False, True), ("synth", True, True), ("synth", False, False)):
            with self.assertRaisesRegex(ValueError, "Holly Gouraud reciprocal"):
                managed.build(SimpleNamespace(holly_stream_reciprocal=stream, holly_gouraud_reciprocal=True,
                                              action=action, package=package), None, None, None)
        with self.assertRaisesRegex(ValueError, "cannot export a package"):
            managed.prepare(None, None, None, None, 1, package_build_id="a" * 32,
                            holly_stream_reciprocal=True, holly_gouraud_reciprocal=True)
        for key in build.holly_gouraud.RECORD_KEYS:
            diagnostic = {"parameters": {key: "x"}}
            with self.assertRaisesRegex(ValueError, "cannot export a package"):
                managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
            with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
                managed.signoff.record_audio(diagnostic)

    def test_holly_gouraud_binds_exact_sampler_and_both_rom_copies_at_each_phase(self):
        source = "cores/fes-common/rtl/holly/"
        rgba, uv, rtl = build.HOLLY_GOURAUD_ROM, build.HOLLY_RECIPROCAL_ROM, build.HOLLY_SAMPLER_RTL
        stock, uv_bytes, rgba_bytes = ((managed.ROOT / (source + name)).read_bytes() for name in (rtl, uv, rgba))
        stream = build.holly_reciprocal.derive(stock)
        g = build.holly_gouraud
        selected = g.derive(stream)
        self.assertEqual(sha256(selected).hexdigest(),
                         "0b75a607fa443bf811eb1f833dc58525d4ce15570a16a81ca183f581caec042e")
        self.assertEqual(sha256(rgba_bytes).hexdigest(),
                         "3361cead2e3eca3e3831c3c836ebf78720b3e68f0ac8cbb46ffa26cade9d6fb0")
        with self.assertRaisesRegex(ValueError, "reviewed streaming sampler"):
            g.derive(stream + b"\n")

        policy = {"holly_stream_reciprocal": build.HOLLY_RECIPROCAL_POLICY, g.KEY: build.HOLLY_GOURAUD_POLICY}
        params = {**policy, "holly_stream_reciprocal_sampler_sha256": sha256(stream).hexdigest(),
                  g.OUTPUT_KEY: g.SAMPLER_SHA256}
        payloads = {uv: uv_bytes, rgba: rgba_bytes}
        sources = {source + rtl: sha256(stock).hexdigest(),
                   **{source + n: sha256(data).hexdigest() for n, data in payloads.items()},
                   **{managed.BOARD + "dreamcast/" + n: sha256((build.HERE / n).read_bytes()).hexdigest()
                      for n in (*build.holly_reciprocal.SOURCES, *g.SOURCES)}}
        fields = {"parameters": params, "source_inputs": sources}
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            local_name = build.PROJECT + ".qsf"
            macros = [build.HOLLY_RECIPROCAL_MACRO, build.HOLLY_GOURAUD_MACRO]
            local_qsf = ("\n".join([*macros, "set_global_assignment -name SYSTEMVERILOG_FILE " + rtl]) + "\n").encode()
            (local / local_name).write_bytes(local_qsf)
            (local / rtl).write_bytes(selected)
            for path in (project, local):
                for name, data in payloads.items():
                    (path / name).write_bytes(data)
            prefix = [*macros, "set_global_assignment -name SYSTEMVERILOG_FILE dreamcast/" + rtl]
            staged = ("\n".join([*prefix, managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT]) + "\n").encode()
            pre = ("\n".join([*prefix, *managed.GAPC_NATIVE_OPT, managed.GAPC_NATIVE_IP[0]]) + "\n").encode()
            post = pre + (managed.GAPC_NATIVE_IP[1] + "\n").encode()
            qsf = project / "golden_top.qsf"
            receipt_path = project.parent / "inputs.json"
            receipt = {**policy, "holly_stream_reciprocal_rom_path": uv, g.ROM_PATH_KEY: rgba,
                       "qsf_sha256": sha256(staged).hexdigest(),
                       "board_inputs": {**policy, "source_sha256":
                                        {rtl: g.SAMPLER_SHA256, local_name: sha256(local_qsf).hexdigest(),
                                         **{n: sha256(data).hexdigest() for n, data in payloads.items()}}}}
            receipt_path.write_text(json.dumps({"dreamcast": receipt}))
            qsf.write_bytes(staged)
            bound = managed.verify_holly_reciprocal_inputs(project, fields)
            self.assertEqual(bound["dreamcast/" + rtl], g.SAMPLER_SHA256)
            self.assertEqual(bound[rgba], g.ROM_SHA256)
            self.assertEqual(bound["dreamcast/" + rgba], g.ROM_SHA256)
            qsf.write_bytes(pre)
            self.assertEqual(managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged), bound)
            qsf.write_bytes(post)

            def verify():
                return managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged, previous_qsf=pre)

            self.assertEqual(verify(), bound)
            for path in (project, local):
                for name, data in payloads.items():
                    rom = path / name
                    rom.write_bytes(data + b"\n")
                    with self.assertRaisesRegex(ValueError, "ROM differs"):
                        verify()
                    rom.unlink()
                    rom.symlink_to((local if path == project else project) / name)
                    with self.assertRaisesRegex(ValueError, "missing or linked"):
                        verify()
                    rom.unlink()
                    rom.write_bytes(data)
            qsf.write_bytes(post.replace(build.HOLLY_GOURAUD_MACRO.encode(), b""))
            with self.assertRaisesRegex(ValueError, "Gouraud macro"):
                verify()
            qsf.write_bytes(post)
            with self.assertRaisesRegex(ValueError, "Gouraud macro"):
                managed.holly_gouraud_qsf(local_qsf.decode(), build.HOLLY_GOURAUD_MACRO, selected=True)
            pipeline = managed.BOARD + "dreamcast/" + g.SOURCES[1]
            sources[pipeline] = "f" * 64
            with self.assertRaisesRegex(ValueError, "Gouraud derivation differs"):
                verify()
            sources[pipeline] = sha256((build.HERE / g.SOURCES[1]).read_bytes()).hexdigest()
            receipt[g.ROM_PATH_KEY] = "dreamcast/" + rgba
            receipt_path.write_text(json.dumps({"dreamcast": receipt}))
            with self.assertRaisesRegex(ValueError, "Gouraud ROM path"):
                verify()

    def test_holly_reciprocal_phase_and_rom_binding(self):
        rtl, rom = build.HOLLY_SAMPLER_RTL, build.HOLLY_RECIPROCAL_ROM
        source = "cores/fes-common/rtl/holly/"
        stock, rom_bytes = ((managed.ROOT / (source + name)).read_bytes() for name in (rtl, rom))
        rtl_bytes = build.holly_reciprocal.derive(stock)
        rtl_sha, rom_sha = (sha256(data).hexdigest() for data in (rtl_bytes, rom_bytes))
        policy = {"holly_stream_reciprocal": build.HOLLY_RECIPROCAL_POLICY}
        raw_inputs = {source + rtl: sha256(stock).hexdigest(), source + rom: rom_sha,
                      **{managed.BOARD + "dreamcast/" + name: sha256((build.HERE / name).read_bytes()).hexdigest()
                         for name in build.holly_reciprocal.SOURCES}}
        fields = {"parameters": {**policy, "holly_stream_reciprocal_sampler_sha256": rtl_sha},
                  "source_inputs": raw_inputs}
        with self.assertRaisesRegex(ValueError, "stock Holly sampler differs"):
            build.holly_reciprocal.derive(stock + b"\n")
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            local_rom, cwd_rom = local / rom, project / rom
            for path, data in ((local / rtl, rtl_bytes), (local_rom, rom_bytes), (cwd_rom, rom_bytes)):
                path.write_bytes(data)
            local_name = build.PROJECT + ".qsf"
            local_qsf = (build.HOLLY_RECIPROCAL_MACRO +
                         "\nset_global_assignment -name SYSTEMVERILOG_FILE " + rtl + "\n").encode()
            (local / local_name).write_bytes(local_qsf)
            prefix = [build.HOLLY_RECIPROCAL_MACRO,
                      "set_global_assignment -name SYSTEMVERILOG_FILE dreamcast/" + rtl]
            staged = ("\n".join([*prefix, managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT]) + "\n").encode()
            pre = ("\n".join([*prefix, *managed.GAPC_NATIVE_OPT, managed.GAPC_NATIVE_IP[0]]) + "\n").encode()
            post = pre + (managed.GAPC_NATIVE_IP[1] + "\n").encode()
            qsf = project / "golden_top.qsf"
            receipt_path = project.parent / "inputs.json"
            receipt = {"dreamcast": {**policy, "holly_stream_reciprocal_rom_path": rom,
                       "qsf_sha256": sha256(staged).hexdigest(),
                       "board_inputs": {**policy, "source_sha256":
                                        {rtl: rtl_sha, rom: rom_sha, local_name: sha256(local_qsf).hexdigest()}}}}
            receipt_path.write_text(json.dumps(receipt))
            qsf.write_bytes(staged)
            bound = managed.verify_holly_reciprocal_inputs(project, fields)
            self.assertEqual(bound[rom], rom_sha)
            self.assertEqual(bound["dreamcast/" + rom], rom_sha)
            self.assertEqual(bound["dreamcast/" + rtl], build.holly_reciprocal.SAMPLER_SHA256)
            with self.assertRaisesRegex(ValueError, "differs from reviewed derivation"):
                managed.verify_holly_reciprocal_inputs(project, {**fields, "parameters": policy})
            helper = managed.BOARD + "dreamcast/" + build.holly_reciprocal.SOURCES[1]
            with self.assertRaisesRegex(ValueError, "derivation differs from canonical"):
                managed.verify_holly_reciprocal_inputs(project, {**fields, "source_inputs": {**raw_inputs, helper: "f"*64}})
            qsf.write_bytes(pre)
            self.assertEqual(managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged), bound)
            qsf.write_bytes(post)
            self.assertEqual(managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged, previous_qsf=pre), bound)
            for changed in (post + b"set_global_assignment -name SDC_FILE drift.sdc\n", staged):
                qsf.write_bytes(changed)
                with self.assertRaises(ValueError):
                    managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged, previous_qsf=pre)
            qsf.write_bytes(post.replace(build.HOLLY_RECIPROCAL_MACRO.encode(), b""))
            with self.assertRaisesRegex(ValueError, "Holly reciprocal macro"):
                managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged)
            qsf.write_bytes(post)
            cwd_rom.unlink()
            with self.assertRaisesRegex(ValueError, "missing or linked"):
                managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged)
            cwd_rom.symlink_to(local_rom)
            with self.assertRaisesRegex(ValueError, "missing or linked"):
                managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged)
            cwd_rom.unlink()
            cwd_rom.write_bytes(rom_bytes)
            local_rom.write_bytes(rom_bytes + b"\n")
            with self.assertRaisesRegex(ValueError, "ROM differs"):
                managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged)
            local_rom.write_bytes(rom_bytes)
            receipt["dreamcast"]["holly_stream_reciprocal_rom_path"] = "dreamcast/" + rom
            receipt_path.write_text(json.dumps(receipt))
            with self.assertRaisesRegex(ValueError, "ROM path"):
                managed.verify_holly_reciprocal_inputs(project, fields, staged_qsf=staged)

    def test_mmu_cam_selector_is_private_project_or_synth_only(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        flag = "--mmu-cam-m20k"
        self.assertFalse(managed.parse_args(["project", *opts]).mmu_cam_m20k)
        project = managed.parse_args(["project", *opts, flag, "--wip"])
        self.assertTrue(project.mmu_cam_m20k)
        self.assertFalse(project.package)
        audio = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        self.assertTrue(managed.parse_args(["synth", *opts, *audio, flag]).mmu_cam_m20k)
        for args in (["build", *opts, flag], ["project", *opts, flag, "--package"],
                     ["synth", *opts, *audio, flag, "--package"]):
            with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args(args)
        with self.assertRaisesRegex(ValueError, "synthesis-only"):
            managed.build(SimpleNamespace(mmu_cam_m20k=True, holly_stream_reciprocal=False, action="build", package=False), None, None, None)
        diagnostic = {"parameters": {"sh4_mmu_cam_storage": build.MMU_CAM_POLICY}}
        with self.assertRaisesRegex(ValueError, "cannot export a package"):
            managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
        with self.assertRaisesRegex(ValueError, "MMU CAM M20K cannot be packaged or sealed"):
            managed.signoff.record_audio(diagnostic)

    def test_icache_validity_tdp_is_private_and_bound_to_design_identity(self):
        opt = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        flag = "--icache-validity-tdp"
        self.assertFalse(managed.parse_args(["project", *opt]).icache_validity_tdp)
        self.assertTrue(managed.parse_args(["project", *opt, flag]).icache_validity_tdp)
        audio = ["--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        self.assertTrue(managed.parse_args(["synth", *opt, *audio, flag]).icache_validity_tdp)
        for action, extra in (("build", []), ("project", ["--package"]), ("synth", [*audio, "--package"])):
            with self.subTest(action=action), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args([action, *opt, flag, *extra])
        with self.assertRaisesRegex(ValueError, "I-cache validity TDP is synthesis-only"):
            managed.build(SimpleNamespace(icache_validity_tdp=True, holly_stream_reciprocal=False,
                                          action="build", package=False), None, None, None)
        for key in (build.ICACHE_VALIDITY_KEY, build.ICACHE_VALIDITY_SHA_KEY):
            diagnostic = {"parameters": {key: "experimental"}}
            with self.assertRaisesRegex(ValueError, "cannot export a package"):
                managed.package_manifest(json.dumps(diagnostic), Path("unused"), wip=True, live_video=True)
            with self.assertRaisesRegex(ValueError, "cannot be packaged or sealed"):
                managed.signoff.record_audio(diagnostic)

        abi = managed.menu.ABI
        rtl = "cores/fes-common/rtl/sh4/" + build.ICACHE_VALIDITY_RTL
        closure = {name: sha256((managed.ROOT / name).read_bytes()).hexdigest()
                   for name in (managed.RECIPE, abi, rtl)}
        envelope = dict(format=2, toolchain="quartus", repository="https://github.com/fes-system/fes",
                        revision="1"*40, source_path="sources/misteross",
                        abi_definition=abi, abi_definition_sha256=closure[abi],
                        dependencies={}, tools={"quartus": "fixture"}, parameters={})
        with patch.object(managed.menu, "create_build_record", return_value=json.dumps(envelope)), \
                patch.object(managed.menu, "captured_source_closure", return_value=(sorted(closure), closure)):
            def record(selected):
                return managed.build_record(SimpleNamespace(capture=lambda *_, **__: {}), envelope["repository"],
                                            envelope["revision"], {}, {}, 4, icache_validity_tdp=selected)

            off, on = [json.loads(record(value)) for value in (False, True)]
            self.assertEqual(off["source_inputs"], on["source_inputs"])
            self.assertNotEqual(off["identities"]["design"], on["identities"]["design"])
            self.assertEqual(off["identities"]["toolchain"], on["identities"]["toolchain"])
            self.assertNotIn(build.ICACHE_VALIDITY_KEY, off["parameters"])
            self.assertEqual(on["parameters"][build.ICACHE_VALIDITY_KEY], build.ICACHE_VALIDITY_POLICY)
            self.assertEqual(on["parameters"][build.ICACHE_VALIDITY_SHA_KEY], closure[rtl])
            closure[rtl] = "b"*64
            with self.assertRaisesRegex(ValueError, "unreviewed Dreamcast I-cache validity RTL"):
                record(True)

    def test_icache_validity_tdp_exact_staged_source_and_qsf(self):
        rtl = build.ICACHE_VALIDITY_RTL
        captured = "cores/fes-common/rtl/sh4/" + rtl
        raw = (managed.ROOT / captured).read_bytes()
        digest = sha256(raw).hexdigest()
        marker = build.icache_validity_record(digest)
        macro = build.ICACHE_VALIDITY_MACRO
        local_name = build.PROJECT + ".qsf"
        assign = "set_global_assignment -name SYSTEMVERILOG_FILE "
        inner = (macro + "\n" + assign + rtl + "\n").encode()
        staged = ("\n".join((managed.GAPC_NATIVE_LAST, managed.GAPC_NATIVE_OLD_OPT,
                            macro, assign + "dreamcast/" + rtl)) + "\n").encode()
        fields = {"parameters": marker, "source_inputs": {captured: digest}}
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            (local / rtl).write_bytes(raw)
            (local / local_name).write_bytes(inner)
            qsf = project / "golden_top.qsf"
            qsf.write_bytes(staged)
            inputs = {"dreamcast": {**marker, "qsf_sha256": sha256(staged).hexdigest(),
                       "board_inputs": {**marker, "source_sha256": {rtl: digest,
                                       local_name: sha256(inner).hexdigest()}}}}
            (project.parent / "inputs.json").write_text(json.dumps(inputs))
            verify = managed.verify_icache_validity_inputs
            self.assertEqual(verify(project, fields, staged_qsf=staged), digest)
            qsf.write_bytes(staged + b"set_global_assignment -name SDC_FILE extra.sdc\n")
            with self.assertRaisesRegex(ValueError, "unexpected native"):
                verify(project, fields, staged_qsf=staged)
            qsf.write_bytes(staged + macro.encode() + b"\n")
            with self.assertRaisesRegex(ValueError, "I-cache validity macro"):
                verify(project, fields)
            qsf.write_bytes(staged)
            (local / rtl).write_bytes(raw + b"\n")
            with self.assertRaisesRegex(ValueError, "unreviewed Dreamcast I-cache validity RTL"):
                verify(project, fields)

    def test_mmu_cam_compile_binding(self):
        rtl_name = build.MMU_CAM_RTL
        policy = {"sh4_mmu_cam_storage": build.MMU_CAM_POLICY}
        mmu = "cores/fes-common/rtl/sh4/" + rtl_name
        rtl_bytes = (managed.ROOT / mmu).read_bytes()
        digest = sha256(rtl_bytes).hexdigest()
        fields = {"parameters": policy, "source_inputs": {mmu: digest}}
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            local = project / "dreamcast"
            local.mkdir(parents=True)
            source = local / rtl_name
            source.write_bytes(rtl_bytes)
            receipt = {"dreamcast": {**policy, "board_inputs": {**policy, "source_sha256": {rtl_name: digest}}}}
            receipt_path = project.parent / "inputs.json"
            receipt_path.write_text(json.dumps(receipt))
            qsf = build.MMU_CAM_MACRO + "\nset_global_assignment -name SYSTEMVERILOG_FILE "
            (local / (build.PROJECT + ".qsf")).write_text(qsf + rtl_name + "\n")
            combined = project / "golden_top.qsf"
            combined_qsf = qsf + "dreamcast/" + rtl_name + "\n"
            combined.write_text(combined_qsf)
            self.assertEqual(managed.verify_mmu_cam_inputs(project, fields), digest)
            for changed in (combined_qsf.replace(build.MMU_CAM_MACRO, ""),
                            combined_qsf.replace("M20K=1", "M20K=0"),
                            combined_qsf + build.MMU_CAM_MACRO + "\n"):
                combined.write_text(changed)
                with self.assertRaisesRegex(ValueError, "MMU CAM macro"):
                    managed.verify_mmu_cam_inputs(project, fields)
            with self.assertRaisesRegex(ValueError, "MMU CAM macro"):
                managed.mmu_cam_qsf(qsf + rtl_name + "\n", build.MMU_CAM_MACRO, selected=True)
            combined.write_text(combined_qsf.replace("dreamcast/", "elsewhere/"))
            with self.assertRaisesRegex(ValueError, "MMU CAM source assignment"):
                managed.verify_mmu_cam_inputs(project, fields)
            combined.write_text(combined_qsf)
            with self.assertRaisesRegex(ValueError, "mismatched managed Dreamcast MMU CAM storage identity"):
                managed.verify_mmu_cam_inputs(project, {**fields, "parameters": {}})
            default_fields = {**fields, "parameters": {}}
            for data in (receipt["dreamcast"], receipt["dreamcast"]["board_inputs"]):
                del data["sh4_mmu_cam_storage"]
            receipt_path.write_text(json.dumps(receipt))
            with self.assertRaisesRegex(ValueError, "MMU CAM macro"):
                managed.verify_mmu_cam_inputs(project, default_fields)
            local_qsf = local / (build.PROJECT + ".qsf")
            local_qsf.write_text(local_qsf.read_text().replace(build.MMU_CAM_MACRO + "\n", ""))
            combined.write_text(combined_qsf.replace(build.MMU_CAM_MACRO + "\n", ""))
            self.assertEqual(managed.verify_mmu_cam_inputs(project, default_fields), digest)
            changed_source = rtl_bytes + b"// changed after capture\n"
            source.write_bytes(changed_source)
            receipt["dreamcast"]["board_inputs"]["source_sha256"][rtl_name] = sha256(changed_source).hexdigest()
            receipt_path.write_text(json.dumps(receipt))
            with self.assertRaisesRegex(ValueError, "MMU CAM source differs from canonical"):
                managed.verify_mmu_cam_inputs(project, default_fields)

    def test_wave_service_cdc_targets_the_generated_console(self):
        def instances(rtl, module):
            return re.findall(r"^\s*" + re.escape(module) +
                              r"\s+(?:#\([^\n]*\)\s+)?(\w+)\s*\(", rtl, re.M)

        # Generate the real wrappers with synthetic vendor port declarations.
        wave, _, lookahead, fifo, *_ = build.AICA_SERVICE_RTL
        memory = [f"{build.PREFIX}mem_{i}" for i in range(12)]
        calibration = [f"{build.PREFIX}s0_axi4lite_test_{i}" for i in range(19)]
        vendor = {
            "EMIF_Qsys/EMIF_Qsys_bb.v": "module mock(\n" +
            ",\n".join(f"input wire {name}" for name in memory + calibration) + "\n);",
            "golden_top.v": "\n".join(f".{name}(LPDDR4B_TEST_{i})" for i, name in enumerate(memory)),
        }
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            core, extras = build.prepare_system(
                tree, board_loader=True, board_gdrom=True, hps_boot=True, native_aica=True,
                aica_sdram=True, aica_audio=True, aica_wet_dsp=True, aica_wave_service=True,
            )
            build.board_top(tree, core, extras, vendor, managed=True, aica_sdram=True, aica_audio=True)
            console, = instances((tree / (build.PROJECT + ".sv")).read_text(), build.SYSTEM)
            service, = instances((tree / (build.SYSTEM + ".sv")).read_text(), wave)
        service_rtl = (build.HERE / (wave + ".sv")).read_text()
        look, = instances(service_rtl, lookahead)
        bulk, = instances(service_rtl, fifo)
        look_rtl = (build.HERE / (lookahead + ".sv")).read_text()
        base = f"{managed.signoff.GUEST}{console}|{service}|"
        expected = {base + f"{look}|{queue}" for queue in instances(look_rtl, fifo)}
        expected.add(base + bulk)
        self.assertEqual(len(expected), 3)

        sdc = (build.HERE / build.AICA_SERVICE_CONSTRAINTS).read_text()
        pattern, = re.findall(r"\[format \{([^{}]*\|%s)\} \$queue\]", sdc)
        queues, = re.findall(r"foreach queue \{([^{}]+)\}", sdc)
        direct, = re.findall(r"fes_wave_service_gray_group \{([^{}]+)\} \$src \$dst", sdc)
        self.assertEqual({pattern % queue for queue in queues.split()} | {direct}, expected)

    def test_generated_rtl_and_staged_files_are_wet_only(self):
        # The unrelated vendor pin/EMIF/HDMI steps are stand-ins. Exercise
        # the real Dreamcast system generator, source copier, QSF, and receipt.
        hps = SimpleNamespace(digest=lambda _: "test-archive",
                              lock=lambda: {"archive": {"sha256": "test-archive"}})
        ramtest = SimpleNamespace(VENDOR_PREFIX="test/", VENDOR_FILES=(),
                                  emif_b_ip=lambda _: "test-emif.ip")
        tools = {"de25_ramtest_tools": ramtest, "de25_hps_tools": hps, "de25_display_tools": display}

        def mock_board_top(directory, *_args, **_kwargs):
            (directory / (build.PROJECT + ".sv")).write_text("// Synthetic board boundary\n")
            (directory / "axil_driver_calibration.sv").write_text("// Synthetic calibration boundary\n")
            return {}, {}, {}

        def mock_audio_stage(directory, *_args):
            for name in ("av_pll.ip", *build.audio.RTL):
                (directory / name).write_text("// Synthetic audio boundary\n")

        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            archive = tree / "synthetic.zip"
            with ZipFile(archive, "w") as vendor:
                for member in ("golden_top.qsf", "EMIF_Qsys/EMIF_Qsys_bb.v", "agilex_reset_release.ip"):
                    vendor.writestr("test/" + member, "")
            with patch.object(build, "load", side_effect=lambda _, tool: tools[tool]), \
                    patch.object(build, "board_top", side_effect=mock_board_top), \
                    patch.object(build.audio, "stage", side_effect=mock_audio_stage):
                projects = {}
                for name, options in (
                    ("silent", {}), ("default", {"aica_audio": True}),
                    ("dry", {"aica_audio": True, "aica_wet_dsp": False}),
                    ("wet", {"aica_audio": True, "aica_wet_dsp": True}),
                    ("service", {"aica_audio": True, "aica_wet_dsp": True, "aica_wave_service": True}),
                    ("gapc", {"aica_audio": True, "aica_wet_dsp": True, "aica_wave_service": True,
                              "gapc_diagnostic": True}),
                ):
                    project = tree / name
                    project.mkdir()
                    build.prepare(project, archive, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, **options)
                    projects[name] = {file.name: file.read_bytes() for file in project.iterdir()}
                unmanaged = tree / "unmanaged"
                unmanaged.mkdir()
                build.prepare(unmanaged, archive)
                unmanaged_qsf = (unmanaged / (build.PROJECT + ".qsf")).read_text()
                self.assertNotIn("FES_DE25_MMU_CAM_M20K", unmanaged_qsf)
                self.assertNotIn("sh4_mmu_cam_storage", json.loads((unmanaged / "inputs.json").read_text()))
                self.assertEqual((unmanaged / build.MMU_CAM_RTL).read_bytes(), projects["silent"][build.MMU_CAM_RTL])
                for files in projects.values():
                    local_qsf = files[build.PROJECT + ".qsf"].decode()
                    self.assertEqual(managed.mmu_cam_qsf(local_qsf, "", selected=False), [])
                    self.assertNotIn("sh4_mmu_cam_storage", json.loads(files["inputs.json"]))
                explicit = tree / "explicit"
                explicit.mkdir()
                build.prepare(explicit, archive, managed=True, mmu_cam_m20k=True)
                explicit_qsf = (explicit / (build.PROJECT + ".qsf")).read_text()
                self.assertEqual(managed.mmu_cam_qsf(explicit_qsf, "", selected=True), [build.MMU_CAM_MACRO])
                self.assertEqual(json.loads((explicit / "inputs.json").read_text())["sh4_mmu_cam_storage"],
                                 build.MMU_CAM_POLICY)
                with self.assertRaisesRegex(ValueError, "requires a private managed"):
                    build.prepare(unmanaged, archive, mmu_cam_m20k=True)
                reciprocal = tree / "reciprocal"
                reciprocal.mkdir()
                build.prepare(reciprocal, archive, managed=True, holly_stream_reciprocal=True)
                reciprocal_qsf = (reciprocal / (build.PROJECT + ".qsf")).read_text()
                self.assertEqual(managed.holly_reciprocal_qsf(reciprocal_qsf, "", selected=True),
                                 [build.HOLLY_RECIPROCAL_MACRO])
                rom = build.HOLLY_RECIPROCAL_ROM
                expected_rom = (build.RTL / "holly" / rom).read_bytes()
                self.assertEqual((reciprocal / rom).read_bytes(), expected_rom)
                self.assertEqual(sha256((reciprocal / build.HOLLY_SAMPLER_RTL).read_bytes()).hexdigest(),
                                 build.holly_reciprocal.SAMPLER_SHA256)
                self.assertEqual(json.loads((reciprocal / "inputs.json").read_text())["source_sha256"][rom],
                                 sha256(expected_rom).hexdigest())
                for files in projects.values():
                    self.assertNotIn(rom, files)
                    self.assertEqual(sha256(files[build.HOLLY_SAMPLER_RTL]).hexdigest(),
                                     build.holly_reciprocal.STOCK_SHA256)
                    self.assertEqual(managed.holly_reciprocal_qsf(files[build.PROJECT + ".qsf"].decode(), "", selected=False), [])
                self.assertFalse((unmanaged / rom).exists())
                with self.assertRaisesRegex(ValueError, "requires a private managed"):
                    build.prepare(unmanaged, archive, holly_stream_reciprocal=True)

                modules = {name + ".sv" for name in build.AICA_SERVICE_RTL} | {build.GDROM_SNAPSHOT_RTL}
                self.assertEqual(set(projects["service"])-set(projects["wet"]), modules)
                self.assertTrue(modules.isdisjoint(projects["wet"]))
                service=projects["service"][build.SYSTEM+".sv"].decode()
                self.assertIn("fes_dreamcast_aica_wave_service wave_service", service)
                self.assertIn(".g2_dma_allow(1'b1)", service)
                self.assertIn(".loader_valid(select_sdram_loader)",service)
                self.assertIn(".audio_muted(aica_service_muted)", service)
                with self.assertRaisesRegex(ValueError, "Wet DSP requires live AICA audio"):
                    build.prepare(tree / "rejected", archive, aica_wet_dsp=True)

        gapc_modules = {name + ".sv" for name in build.GAPC_RTL}
        self.assertEqual(set(projects["gapc"]) - set(projects["service"]), gapc_modules)
        for mode, selected in (("service", False), ("gapc", True)):
            files = projects[mode]
            local_qsf = files[build.PROJECT + ".qsf"].decode()
            self.assertEqual(managed.gapc_qsf(local_qsf, "", selected=selected),
                             [build.GAPC_MACRO] if selected else [])
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf, "", selected=not selected)
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf, build.GAPC_MACRO, selected=selected)
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf + "\n" + build.GAPC_MACRO + "\n", "", selected=selected)
            inputs = json.loads(files["inputs.json"])
            self.assertEqual(inputs.get("gapc_diagnostic"), build.GAPC_PROFILE if selected else None)
            for module in gapc_modules:
                self.assertEqual(inputs["source_sha256"].get(module),
                                 sha256(files[module]).hexdigest() if selected else None)
        service, gapc = (projects[mode][build.SYSTEM + ".sv"] for mode in ("service", "gapc"))
        self.assertEqual(service.split(b");", 1)[0], gapc.split(b");", 1)[0])
        self.assertNotIn(b"fes_dreamcast_gap_related gapc", service)
        self.assertIn(b"fes_dreamcast_gap_related gapc", gapc)

        self.assertEqual(projects["default"], projects["dry"])
        name = build.SYSTEM + ".sv"
        stock, wet = projects["dry"][name].decode(), projects["wet"][name].decode()
        old_instance = "fes_aica_boot #(.MIX_AUDIO(1'b1)) aica"
        new_instance = "fes_aica_boot_wet #(.MIX_AUDIO(1'b1), .WET_DSP(1'b1)) aica"
        self.assertEqual(stock.count(old_instance), 1)
        added = set(build.AICA_SERVICE_PORTS) | {"local_voice_ready", "local_voice_data", "g2_dma_allow", "external_wave_invalidate"}
        no_exported_service = "\n".join(line for line in wet.split("\n") if not
            any(line.startswith("        ." + pin + "(") for pin in added))
        self.assertEqual(no_exported_service, stock.replace(old_instance, new_instance))
        self.assertIn("fes_aica_boot aica", projects["silent"][name].decode())
        for project, files in projects.items():
            selected = project in ("wet", "service", "gapc")
            files_qsf = files[build.PROJECT + ".qsf"].decode().splitlines()
            hashes = json.loads(files["inputs.json"])["source_sha256"]
            service = project in ("service", "gapc")
            macro = build.GDROM_SNAPSHOT_MACRO
            qsf = "\n".join(files_qsf)
            self.assertEqual(files_qsf.count(macro), int(service))
            self.assertEqual(managed.gdrom_snapshot_qsf(qsf, "", selected=service),
                             [macro] if service else [])
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GD-ROM profile storage macro"):
                managed.gdrom_snapshot_qsf(qsf, macro, selected=service)
            self.assertEqual(("set_global_assignment -name SYSTEMVERILOG_FILE " + build.GDROM_SNAPSHOT_RTL)
                             in files_qsf, service)
            self.assertEqual(build.GDROM_SNAPSHOT_RTL in hashes, service)
            if service:
                self.assertEqual(hashes[build.GDROM_SNAPSHOT_RTL], sha256(files[build.GDROM_SNAPSHOT_RTL]).hexdigest())
            for source in WET_SOURCES:
                self.assertEqual(source in files, selected, (project, source))
                self.assertEqual(source in hashes, selected, (project, source))
                self.assertEqual(files_qsf.count("set_global_assignment -name SYSTEMVERILOG_FILE " + source),
                                 int(selected), (project, source))
                if selected:
                    self.assertEqual(files[source], (build.RTL / "sh4" / source).read_bytes())
                    self.assertEqual(hashes[source], sha256(files[source]).hexdigest())
