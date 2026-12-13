"""The opt-in Dreamcast shell variant without qsys_top interconnect pipeline stages."""

from contextlib import redirect_stderr
from hashlib import sha256
from io import StringIO
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

from boards.de25nano.dreamcast import build, shell_latency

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

ROOT = Path(__file__).resolve().parents[1]
CONNECTION = ('        <altera:connection_parameter altera:parameter_name="qsys_mm.maxAdditionalLatency" '
              'altera:parameter_value="{}"></altera:connection_parameter>\n')
STAGE = "\tqsys_top_altera_avalon_st_pipeline_stage_1930_oiupeiq #(\n\t\t.BITS_PER_SYMBOL (1)\n\t) {} (\n\t);\n"
NI = "qsys_top/altera_merlin_axi_slave_ni_19135/synth/"
INTERCONNECT = "qsys_top/altera_mm_interconnect_1920/synth/"
NAMES = {
    "f2sdram": INTERCONNECT + "qsys_top_altera_mm_interconnect_1920_newf2sd.v",
    "lw": INTERCONNECT + "qsys_top_altera_mm_interconnect_1920_newlwbr.v",
    "interface": NI + "qsys_top_altera_merlin_axi_slave_ni_19135_newifce.sv",
    "read": NI + "qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_newread.v",
    "write": NI + "qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_newwrit.v",
    "fifo": "qsys_top/altera_avalon_sc_fifo_1932/synth/qsys_top_altera_avalon_sc_fifo_1932_22gxxgi.v",
}


def module(name):
    return Path(name).name.rsplit(".", 1)[0]


def wrapper(name, instance):
    return (f"module {module(name)} #(\n\t\tparameter USE_MEMORY_BLOCKS   = 0\n\t) (\n\t);\n"
            f"\t{module(NAMES['fifo'])} #(\n\t\t.USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),\n"
            f"\t\t.SYNC_RESET          (SYNC_RESET)\n\t) {instance} (\n\t);\nendmodule\n")


class ShellLatencyTests(unittest.TestCase):
    def project(self, values=("0", "0"), stages=(0, 0), extra="", shared=False):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        directory = Path(temp.name)
        project = directory / "project"
        read = NAMES["write" if shared else "read"]
        files = {
            "qsys_top.qsys": "".join(CONNECTION.format(value) for value in values),
            "qsys_top/synth/qsys_top.v": (
                f"module qsys_top ();\n\t{module(NAMES['f2sdram'])} mm_interconnect_0 (\n\t);\n"
                f"\t{module(NAMES['lw'])} mm_interconnect_1 (\n\t);\n{extra}endmodule\n"),
            NAMES["f2sdram"]: (
                f"module {module(NAMES['f2sdram'])} ();\n\t{module(NAMES['interface'])} #(\n\t\t.ID_WIDTH (5)\n"
                "\t) subsys_hps_f2sdram_adapter_axi4_sub_agent (\n\t);\n" +
                "".join(STAGE.format(f"agent_pipeline_{index}") for index in range(stages[0])) + "endmodule\n"),
            NAMES["lw"]: (f"module {module(NAMES['lw'])} ();\n" +
                          "".join(STAGE.format(f"mux_pipeline_{index}") for index in range(stages[1])) + "endmodule\n"),
            NAMES["interface"]: (
                f"module {module(NAMES['interface'])} ();\n"
                f"    {module(NAMES['write'])} #(\n        .SYNC_RESET          (SYNC_RESET)\n    ) write_rsp_fifo (\n    );\n"
                f"    {module(read)} #(\n        .SYNC_RESET          (SYNC_RESET)\n    ) read_rsp_fifo (\n    );\n"
                "endmodule\n"),
            NAMES["read"]: wrapper(NAMES["read"], "my_altera_avalon_sc_fifo_rd"),
            NAMES["write"]: wrapper(NAMES["write"], "my_altera_avalon_sc_fifo_wr"),
            NAMES["fifo"]: f"module {module(NAMES['fifo'])} ();\nendmodule\n",
        }
        for name, text in files.items():
            path = project / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        (directory / "inputs.json").write_text(json.dumps({"dreamcast": {shell_latency.KEY: shell_latency.POLICY}}))
        (directory / "generation.json").write_text("{}\n")
        return directory

    def pins(self, project):
        return {NAMES[name]: sha256((project / NAMES[name]).read_bytes()).hexdigest()
                for name in ("read", "interface", "f2sdram", "fifo")}

    def test_option_is_opt_in_and_only_for_the_fixed_wet_profile(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
        fixed = ["--wet-wip-profile", managed.WET_WIP_PROFILE, "--holly-city", "--city-preserve-ta-reset"]
        self.assertFalse(managed.parse_args(["build", *opts, *fixed]).shell_latency_0)
        chosen = managed.parse_args(["build", *opts, *fixed, "--shell-latency-0"])
        self.assertTrue(chosen.shell_latency_0 and chosen.holly_city and chosen.package)
        self.assertEqual(chosen.seed, managed.WET_WIP_SEED)
        with redirect_stderr(StringIO()) as stderr, self.assertRaises(SystemExit):
            managed.parse_args(["project", *opts, "--wip", "--shell-latency-0"])
        self.assertIn("--shell-latency-0 requires --wet-wip-profile", stderr.getvalue())
        # The owner scoped the setting to the window profile. Nothing shared takes it from here.
        self.assertNotIn("shell_latency", (ROOT / "boards/de25nano/machine/board.py").read_text())
        self.assertNotIn("maxAdditionalLatency", (ROOT / "boards/de25nano/scanout/build.py").read_text())
        self.assertNotIn(shell_latency.KEY.removeprefix("dreamcast_"), " ".join(
            (*managed.WET_WIP_FLAGS, *managed.WET_WIP_EXCLUDED)))

    def test_record_names_the_variant_and_it_cannot_be_packaged(self):
        scanout = Mock()
        abi = managed.menu.ABI
        scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
        version = "Version 26.3.0 Build 114 fixture sha256:"
        tools = {name: version + digit * 64 for name, digit in
                 (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
        flags = {key: True for key in managed.WET_WIP_FLAGS}
        wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "pfg_native_identity": version + "2" * 64}

        def record(**overrides):
            return managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40,
                                        tools, {"toolchain": "quartus"}, 4, **(flags | overrides))

        city = {"city_renderer": True, "city_preserve_ta_reset": True}
        sealed = json.loads(record(**wet, **city))
        request = record(**wet, **city, shell_latency_0=True)
        variant = json.loads(request)
        self.assertNotIn(shell_latency.KEY, sealed["parameters"])
        self.assertEqual(variant["parameters"], sealed["parameters"] | {shell_latency.KEY: shell_latency.POLICY})
        self.assertEqual(variant["source_inputs"], sealed["source_inputs"])
        self.assertIn("boards/de25nano/dreamcast/shell_latency.py", variant["source_inputs"])
        self.assertNotEqual(variant["identities"]["design"], sealed["identities"]["design"])
        self.assertNotEqual(managed.build_identity(request), managed.build_identity(record(**wet, **city)))
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            record(shell_latency_0=True)
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            managed.prepare(None, None, None, None, 4, shell_latency_0=True, **flags)
        # Refused before wet admission is consulted, so no fitted review can admit it.
        admitted = {"package_timing_admission": True}
        with patch.object(managed.signoff, "require_wet_admission") as admission:
            with self.assertRaisesRegex(ValueError, "Shell latency 0 measurement records cannot export"):
                managed.package_manifest(request, None, wip=True, live_video=True, timing=admitted)
            admission.assert_not_called()

    def test_build_stops_before_the_fitted_reviews(self):
        source = (ROOT / "boards/de25nano/dreamcast/managed.py").read_text()
        timing = source.index('if args.package and not timing["all_reported_timing_pass"]:')
        stop = source.index("if shell_latency_0:\n                # The fit, its reports and timing.json")
        review = source.index("review = menu.async_inputs.collect(")
        self.assertLess(timing, stop)
        self.assertLess(stop, review)
        self.assertIn("return\n            review = menu.async_inputs.collect(", source)
        generate = source.index("scanout.generate(selected, combined, hps, display")
        gate = source.index("shell_interconnects = shell_latency.verify_generated(local.parent)")
        recipes = source.index("for storage in generated_fifos:\n                storage(scanout, selected / \"combined/hps\", apply=True)")
        self.assertLess(generate, gate)
        self.assertLess(gate, recipes)

    def test_integration_sets_the_latency_once_before_qsys_top_is_saved(self):
        self.assertEqual(shell_latency.TCL, "set_domain_assignment {$system} qsys_mm.maxAdditionalLatency 0\n")
        board = (ROOT / "boards/de25nano/machine/board.py").read_text()
        self.assertIn("set_domain_assignment {{$system}} qsys_mm.maxAdditionalLatency {WINDOW_MAX_ADDITIONAL_LATENCY}", board)
        anchor = 'save_system "/p/qsys_top.qsys"\n'
        script = "load_system $peripheral_system\nsave_system $peripheral_system\n\nload_system top\n" + anchor + "tail\n"
        shell_latency.verify_staged(script, chosen=False)
        staged = shell_latency.stage(script, anchor)
        self.assertEqual(staged, script.replace(anchor, shell_latency.TCL + anchor))
        shell_latency.verify_staged(staged, chosen=True)
        for changed in (script, staged.replace(" 0\n", " 4\n"), staged + shell_latency.TCL,
                        staged.replace(shell_latency.TCL + anchor, shell_latency.TCL + "add_instance x y\n" + anchor),
                        shell_latency.TCL + script, staged + anchor):
            with self.subTest(changed=changed), self.assertRaisesRegex(ValueError, "assignment differs"):
                shell_latency.verify_staged(changed, chosen=True)
        with self.assertRaisesRegex(ValueError, "unexpected Dreamcast shell latency"):
            shell_latency.verify_staged(staged, chosen=False)
        for changed, where in ((staged, anchor), (script, "load_system top\n"), (script + anchor, anchor)):
            with self.assertRaisesRegex(ValueError, "anchor differs"):
                shell_latency.stage(changed, where)

    def test_generated_system_is_refused_unless_both_interconnects_lose_their_stages(self):
        project = self.project() / "project"
        checked = shell_latency.verify_generated(project)
        self.assertEqual(checked["connections"], 2)
        self.assertEqual({name: (entry["path"], entry["pipeline_stages"])
                          for name, entry in checked["interconnects"].items()},
                         {"mm_interconnect_0": (NAMES["f2sdram"], 0), "mm_interconnect_1": (NAMES["lw"], 0)})
        self.assertEqual(checked["interconnects"]["mm_interconnect_0"]["sha256"],
                         sha256((project / NAMES["f2sdram"]).read_bytes()).hexdigest())
        for values in (("4", "4"), ("0", "4"), ()):
            with self.subTest(values=values), self.assertRaisesRegex(ValueError, "latency differs"):
                shell_latency.verify_generated(self.project(values=values) / "project")
        with self.assertRaisesRegex(ValueError, "mm_interconnect_0 has 10 pipeline stage"):
            shell_latency.verify_generated(self.project(stages=(10, 0)) / "project")
        with self.assertRaisesRegex(ValueError, "mm_interconnect_1 has 6 pipeline stage"):
            shell_latency.verify_generated(self.project(stages=(0, 6)) / "project")
        third = f"\t{module(NAMES['lw'])} mm_interconnect_2 (\n\t);\n"
        with self.assertRaisesRegex(ValueError, "interconnect set differs"):
            shell_latency.verify_generated(self.project(extra=third) / "project")

    def test_first_generation_names_the_read_fifo_sources_to_record(self):
        directory = self.project()
        project = directory / "project"
        self.assertEqual(shell_latency.read_fifo_sources(project),
                         (NAMES["read"], (NAMES["interface"], NAMES["f2sdram"], NAMES["fifo"])))
        pins = self.pins(project)
        scanout = Mock()
        scanout.replace_once = lambda source, before, after: (
            source.replace(before, after) if source.count(before) == 1 else self.fail("not once"))
        with patch.object(shell_latency, "HPS_READ_FIFO_SOURCE_HASHES", {}):
            with self.assertRaises(ValueError) as refused:
                managed.hps_read_fifo_storage(scanout, directory, apply=True)
        message = str(refused.exception)
        self.assertIn("boards/de25nano/dreamcast/shell_latency.py", message)
        for name, digest in pins.items():
            self.assertIn(f'"{name}":\n        "{digest}",', message)
        self.assertNotIn(managed.HPS_READ_FIFO_WRAPPER, message)
        self.assertFalse((directory / "dreamcast-hps-read-fifo-original.v").exists())
        self.assertEqual(json.loads((directory / "generation.json").read_text()), {})

        original = (project / NAMES["read"]).read_bytes()
        untouched = {name: (project / NAMES[name]).read_bytes() for name in ("write", "interface", "f2sdram", "fifo")}
        with patch.object(shell_latency, "HPS_READ_FIFO_SOURCE_HASHES", pins):
            managed.hps_read_fifo_storage(scanout, directory, apply=True)
            managed.hps_read_fifo_storage(scanout, directory)
            receipt = json.loads((directory / "generation.json").read_text())["dreamcast_hps_read_fifo"]
            self.assertEqual((receipt["path"], receipt["source_sha256"]), (NAMES["read"], pins))
            self.assertEqual((directory / "dreamcast-hps-read-fifo-original.v").read_bytes(), original)
            self.assertEqual((project / NAMES["read"]).read_text(),
                             original.decode().replace("(USE_MEMORY_BLOCKS),", "(1),"))
            for name, data in untouched.items():
                self.assertEqual((project / NAMES[name]).read_bytes(), data)
            (project / NAMES["interface"]).write_text((project / NAMES["interface"]).read_text() + "\n")
            with self.assertRaisesRegex(ValueError, "not the recorded ones"):
                managed.hps_read_fifo_storage(scanout, directory)
        # The latency-4 pins never admit the variant, and the variant's never replace them.
        with patch.object(shell_latency, "HPS_READ_FIFO_SOURCE_HASHES", managed.HPS_READ_FIFO_SOURCE_HASHES):
            with self.assertRaisesRegex(ValueError, "not the recorded ones"):
                managed.hps_read_fifo_storage(scanout, directory)
        self.assertEqual(managed.HPS_READ_FIFO_SOURCE_HASHES[managed.HPS_READ_FIFO_WRAPPER],
                         "7110bef3c734a17f5e3e7fadd79b03f71eb66a50f9793aee295389b602633818")

    def test_a_shared_read_and_write_wrapper_is_refused(self):
        project = self.project(shared=True) / "project"
        with self.assertRaisesRegex(ValueError, "shares one FIFO wrapper"):
            shell_latency.read_fifo_sources(project)

    def test_unselected_projects_keep_the_recorded_latency_4_sources(self):
        directory = self.project()
        (directory / "inputs.json").write_text(json.dumps({"dreamcast": {}}))
        with self.assertRaises(FileNotFoundError) as missing:
            managed.hps_read_fifo_storage(Mock(), directory, apply=True)
        self.assertIn("tk4g2fi", str(missing.exception))
        (directory / "inputs.json").write_text(json.dumps({"dreamcast": {shell_latency.KEY: "other"}}))
        with self.assertRaisesRegex(ValueError, "unknown Dreamcast shell latency selection"):
            managed.hps_read_fifo_storage(Mock(), directory, apply=True)


if __name__ == "__main__":
    unittest.main()
