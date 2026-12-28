from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path

from scripts import build_fes_zx81_quartus as producer
from scripts import quartus_vo_evidence
from scripts.fes_build_common import BuildError, require_committed_parent_config
from scripts.fes_de10nano_evidence import HPS_DDR_CFG_PORTS, hps_ddr_layout
from tests.quartus_timing_fixture import MISS_REPORT, PASSING_REPORT

ROOT = Path(__file__).resolve().parents[1]
BUILD_ID = "0123456789abcdef0123456789abcdef"


def clocks_table(system_period="19.144", audio_period="81.364", pixel_period="13.464") -> str:
    rows = [("FPGA_CLK1_50", "Base", "20.000"),
            (producer.CLOCKS["system"][0], "Generated", system_period),
            (producer.CLOCKS["audio"][0], "Generated", audio_period),
            (producer.CLOCKS["pixel"][0], "Generated", pixel_period)]
    rule = "+------------+-----------+--------+\n"
    return ("; Clocks ;\n" + rule + "; Clock Name ; Type ; Period ;\n" + rule
            + "".join(f"; {name} ; {kind} ; {period} ;\n" for name, kind, period in rows) + rule)


def pll_report(system="52.224", audio="12.288", pixel="74.249999") -> str:
    out = ""
    for label, generated in (("system", system), ("audio", audio), ("pixel", pixel)):
        out += f";         -- {producer.CLOCKS[label][1]} ;    ;\n"
        out += f";             -- Output Clock Frequency          ; {generated} MHz ;\n"
    return out


def fit_report(*, mlab="0", dsp="3", lane_location=None, lane_mif=None, extra_ram=None, extra_lane=False,
               pin_standard="3.3-V LVTTL") -> str:
    rule = "+------+------+-------------+-----+----------+\n"
    rams = []
    for lane, location in enumerate(producer.LANE_LOCATIONS):
        if lane == 0 and lane_location:
            location = lane_location
        mif = lane_mif if lane == 0 and lane_mif else f"zx81_rom_lane{lane}.mif"
        rams.append((f"zx81_machine:machine|zx81_rom_link:rom|zx81_rom_lane_quartus:lane{lane}|altsyncram:rom|ALTSYNCRAM",
                     "ROM", "1", mif, location))
    if extra_lane:
        rams.append((rams[0][0].replace("lane0", "lane12"), "ROM", "1", "zx81_rom_lane12.mif", "M10K_X5_Y50_N0"))
    rams.append(("zx81_machine:machine|zx81_dpram:save_ram|altsyncram:a|ALTSYNCRAM", "True Dual Port", "2",
                 "None", extra_ram or "M10K_X41_Y76_N0, M10K_X55_Y73_N0"))
    ram_table = ("; Fitter RAM Summary ;\n" + rule + "; Name ; Mode ; M10K blocks ; MIF ; Location ;\n" + rule
                 + "".join(f"; {n} ; {m} ; {b} ; {f} ; {loc} ;\n" for n, m, b, f, loc in rams) + rule)
    pin_rule = "+----------+------------+----------+----------+--------+-------------+\n"
    pins = ("; All Package Pins ;\n" + pin_rule
            + "; Location ; Pad Number ; I/O Bank ; Pin Name/Usage ; Dir. ; I/O Standard ;\n" + pin_rule
            + "".join(f"; {location} ; 1 ; 3B ; {name} ; output ; {pin_standard} ;\n"
                      for name, location in producer.AUDIO_PINS.items()) + pin_rule)
    return (f"; Total MLAB memory bits                                      ; {mlab}                     ;       ;\n"
            f"; Total DSP Blocks                                            ; {dsp} / 112               ; 3 %   ;\n"
            + ram_table + "\n" + pins + "\n" + pll_report())


def vo_netlist(**overrides) -> str:
    layout = hps_ddr_layout(ROOT)
    ports = {}
    for port, (_, width) in HPS_DDR_CFG_PORTS.items():
        bits = [("vcc" if layout[port] >> index & 1 else "gnd") for index in reversed(range(width))]
        ports[port] = "{" + ",".join(bits) + "}"
    ports.update({f"cmd_valid_{n}": "gnd" for n in range(1, 6)})
    ports.update({f"wr_valid_{n}": "gnd" for n in range(4)})
    ports["cmd_valid_0"] = "\\memory|port0|m_read~0_combout "
    ports["cmd_data_0"] = "{gnd,\\memory|port0|a~1_combout ,gnd,\\memory|port0|m_read~0_combout }"
    ports.update(overrides)
    body = ",\n".join(f"\t.{port}({value})" for port, value in ports.items())
    return f"// post-fit\nmodule top();\ncyclonev_hps_interface_fpga2sdram \\memory|f2sdram (\n{body});\nendmodule\n"


class IdentityTests(unittest.TestCase):
    def test_identity_matches_the_oss_producer(self) -> None:
        from scripts import build_fes_zx81_oss as oss
        for name in ("CORE_ID", "NAME", "DESCRIPTION", "VERSION", "ROM_ID", "ROM_BYTES"):
            self.assertEqual(getattr(producer, name), getattr(oss, name), name)
        self.assertEqual(producer.ROM_BYTES, 8192 + 4096)

    def test_options_name_every_value_the_core_accepts(self) -> None:
        import re
        options = json.loads((ROOT / "cores/fes-zx81/fes/options.json").read_text())
        self.assertEqual(options["layout"], "fes.machine.model")
        top = (ROOT / "cores/fes-zx81/rtl/top.v").read_text()
        for word, parameter in enumerate(("MODEL_MAX", "MEMORY_MAX")):
            last = int(re.search(rf"\.{parameter}\(4'd(\d+)\)", top).group(1))
            option = options["options"][word]
            self.assertEqual(option["word"], word)
            self.assertEqual([choice["value"] for choice in option["choices"]], list(range(last + 1)))
        codes = re.findall(r"`define ZX81_MODEL_ID_(\w+) 2'd(\d)", (ROOT / "cores/fes-zx81/rtl/zx81_model.vh").read_text())
        self.assertEqual({choice["id"]: choice["value"] for choice in options["options"][0]["choices"]},
                         {name.lower(): int(value) for name, value in codes})


class RegistryTests(unittest.TestCase):
    def test_the_row_selects_this_producer(self) -> None:
        recipe = producer.selected_recipe(ROOT)
        self.assertEqual(producer.recipe_seeds(recipe), (1, 2, 3))
        self.assertEqual(recipe["lock_path"], producer.LOCK)

    def test_registry_mismatch_is_refused(self) -> None:
        import shutil
        import tempfile
        with tempfile.TemporaryDirectory() as directory:
            fake = Path(directory) / "a" / "b"
            registry = fake.parents[1] / producer.REGISTRY
            registry.parent.mkdir(parents=True)
            text = (ROOT.parents[1] / producer.REGISTRY).read_text()
            shutil.copytree(ROOT / "cores/fes-zx81", fake / "cores/fes-zx81", dirs_exist_ok=True)
            # The first match of each is the DE10 row, the family's only Lite row.
            for old, new, message in (
                    ('producer_script = "scripts/build_fes_zx81_quartus.py"',
                     'producer_script = "scripts/build_fes_zx81_oss.py"', "must select"),
                    ('version = "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition"\nedition = "lite"',
                     'version = "Version 17.0.1 Build 1 01/01/2017 SJ Lite Edition"\nedition = "lite"',
                     "version differs"),
                    ('front_end = "quartus-lite"', 'front_end = "yosys"', "must elaborate with Quartus Lite"),
                    ('device_family = "cyclonev"', 'device_family = "agilex5"', "edition or device family differs")):
                self.assertIn(old, text)
                registry.write_text(text.replace(old, new, 1))
                with self.subTest(message), self.assertRaisesRegex(BuildError, message):
                    producer.selected_recipe(fake)


    def test_parent_registry_must_be_committed(self) -> None:
        # Also the guard the advisory OSS producer applies to advisory-pnr-recipes.toml.
        import subprocess
        import tempfile

        def git(repo, *args):
            subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True)

        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            module = repo / "sources/misteross"
            module.mkdir(parents=True)
            registry = repo / producer.REGISTRY
            git(repo, "init", "-q")
            with self.assertRaisesRegex(BuildError, "not tracked"):
                require_committed_parent_config(module, producer.REGISTRY)
            registry.parent.mkdir(parents=True)
            registry.write_text("[[recipes]]\n")
            with self.assertRaisesRegex(BuildError, "not tracked"):
                require_committed_parent_config(module, producer.REGISTRY)
            git(repo, "add", producer.REGISTRY)
            git(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "r")
            require_committed_parent_config(module, producer.REGISTRY)
            registry.write_text("[[recipes]]\nseeds = [9]\n")
            with self.assertRaisesRegex(BuildError, "must be committed"):
                require_committed_parent_config(module, producer.REGISTRY)


class DatabaseTests(unittest.TestCase):
    def test_database_is_found_by_digest_in_cache_then_repo_local_install(self):
        import tempfile
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            cached = work / "cache/tools/mistral/abc/install/share/mistral/source"
            cached.mkdir(parents=True)
            local = work / "root" / producer.REPO_LOCAL_MISTRAL
            tried = []

            def read(path, pins):
                tried.append(path)
                self.assertEqual(pins, producer.ROM_DATABASE_SHA256)
                if path != local:
                    raise ValueError("digest differs")
                return {"database": "pinned"}

            with patch.dict("os.environ", {}), patch.object(producer.rom_map, "read_database", side_effect=read):
                import os
                os.environ.pop("FES_ZX81_MISTRAL_DATABASE", None)
                self.assertEqual(producer.rom_database(work / "cache", work / "root"), {"database": "pinned"})
                self.assertEqual(tried, [cached, local])
            with patch.dict("os.environ", {}), \
                    patch.object(producer.rom_map, "read_database", side_effect=ValueError("digest differs")):
                import os
                os.environ.pop("FES_ZX81_MISTRAL_DATABASE", None)
                with self.assertRaisesRegex(BuildError, "make toolchain-fes-zx81"):
                    producer.rom_database(None, work / "root")


class ProjectTests(unittest.TestCase):
    def qsf(self, seed=1) -> str:
        return producer.project_qsf(ROOT, ROOT / "build/test-project", BUILD_ID, seed,
                                    producer.selected_recipe(ROOT))

    def test_project_selects_the_quartus_rom_link_and_no_socket(self) -> None:
        text = self.qsf()
        self.assertIn(producer.ROM_LINK, text)
        self.assertNotIn("cores/fes-zx81/rtl/zx81_rom_link.v", text)
        self.assertNotIn("zx81_expansion_socket", text)
        self.assertIn("set_parameter -name EXPANSION_SOCKET 0", text)
        self.assertIn(f"FES_ZX81_BUILD_ID=128'h{BUILD_ID}", text)
        self.assertIn('VERILOG_MACRO "QUARTUS=1"', text)
        self.assertIn('VERILOG_MACRO "FES_ZX81_ROM_LINK=1"', text)
        self.assertIn("SEED 1\n", text)
        self.assertIn(producer.I2C_SITE, text)

    def test_project_pins_every_rom_lane(self) -> None:
        text = self.qsf()
        for lane, row in enumerate((*range(73, 81), *range(52, 56))):
            self.assertIn(f"set_location_assignment M10K_X5_Y{row}_N0 -to "
                          f'"*|zx81_rom_link:rom|zx81_rom_lane_quartus:lane{lane}|*"', text)
        self.assertEqual(text.count("zx81_rom_lane_quartus:lane"), producer.ROM_LANES)
        self.assertNotIn("ZX81_MODEL_", text)

    def test_project_writes_a_compressed_rbf(self) -> None:
        text = self.qsf()
        self.assertIn("set_global_assignment -name ON_CHIP_BITSTREAM_DECOMPRESSION ON", text)
        self.assertNotIn("ON_CHIP_BITSTREAM_DECOMPRESSION OFF", text)

    def test_canonical_qsf_ignores_build_id_seed_and_run_path(self) -> None:
        recipe = producer.selected_recipe(ROOT)
        a_dir = ROOT / "build/a/signoff/seed-1"
        b_dir = ROOT / "build/somewhere/else/deeper/repeat/seed-2"
        a = producer.canonical_qsf(producer.project_qsf(ROOT, a_dir, BUILD_ID, 1, recipe), ROOT, a_dir)
        b = producer.canonical_qsf(producer.project_qsf(ROOT, b_dir, "f" * 32, 2, recipe), ROOT, b_dir)
        self.assertEqual(a, b)
        self.assertNotIn(BUILD_ID, a)
        self.assertIn('"<ROOT>/cores/fes-zx81/quartus/zx81_rom_link.v"', a)
        digest = producer.canonical_qsf_sha256(ROOT, recipe)
        self.assertRegex(digest, "^[0-9a-f]{64}$")

    def test_project_must_match_the_recorded_qsf(self) -> None:
        import tempfile
        recipe = producer.selected_recipe(ROOT)
        digest = producer.canonical_qsf_sha256(ROOT, recipe)
        # The project must sit under the module root; build/ is untracked and may be absent.
        (ROOT / "build").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / "build") as directory:
            producer.write_project(ROOT, Path(directory) / "ok", BUILD_ID, 2, recipe, digest)
            with self.assertRaisesRegex(BuildError, "differs from the canonical QSF"):
                producer.write_project(ROOT, Path(directory) / "bad", BUILD_ID, 1, recipe, "0" * 64)

    def test_uncompressed_rbf_is_refused(self) -> None:
        from types import SimpleNamespace
        from unittest.mock import patch
        with patch.object(producer, "rbf_load", return_value=SimpleNamespace(compressed=False)):
            with self.assertRaisesRegex(BuildError, "must be compressed"):
                producer.require_compressed_rbf(b"x")
        with patch.object(producer, "rbf_load", return_value=SimpleNamespace(compressed=True)):
            producer.require_compressed_rbf(b"x")
        with patch.object(producer, "rbf_load", side_effect=ValueError("short")):
            with self.assertRaisesRegex(BuildError, "not a readable"):
                producer.require_compressed_rbf(b"x")

    def test_sealed_rbf_is_the_canonical_encoding_of_the_quartus_cram(self) -> None:
        from scripts.cyclonev_rbf import LoadedRbf, _cram_bytes, _header_bytes, cram_set, rbf_load, rbf_save
        from tests.test_cyclonev_rbf import TINY
        cram = bytearray(_cram_bytes(TINY))
        for x, y in ((1, 3), (2, 40), (5, 77), (6, 200)):
            cram_set(cram, TINY, x, y, 1)
        canonical = rbf_save(LoadedRbf(die=TINY, header=bytes(_header_bytes(TINY)), cram=cram,
                                       compressed=True), compressed=True)
        reference = rbf_load(canonical, TINY).cram
        self.assertTrue(any(reference))
        # Quartus ends its compressed stream with a different tail and postamble;
        # the kit's RBF reader accepts only the canonical form.
        postamble = TINY.postamble_1 + 2 + 12 + TINY.postamble_2
        quartus_like = canonical[:-postamble] + bytes.fromhex("d715efba0f000f00f06044") + b"\xff" * 40
        self.assertEqual(rbf_load(quartus_like, TINY).cram, reference)
        self.assertEqual(producer.canonical_rbf(quartus_like, TINY), canonical)
        self.assertEqual(producer.canonical_rbf(canonical, TINY), canonical)
        uncompressed = rbf_save(rbf_load(canonical, TINY), compressed=False)
        with self.assertRaisesRegex(BuildError, "must be compressed"):
            producer.canonical_rbf(uncompressed, TINY)

    def test_only_declared_seeds_and_valid_build_ids(self) -> None:
        with self.assertRaisesRegex(BuildError, "not a declared sign-off seed"):
            self.qsf(seed=4)
        with self.assertRaisesRegex(BuildError, "32 lowercase hexadecimal"):
            producer.project_qsf(ROOT, ROOT / "build/x", "XYZ", 1, producer.selected_recipe(ROOT))

    def test_quartus_rom_link_keeps_the_lane_interface(self) -> None:
        text = (ROOT / producer.ROM_LINK).read_text()
        self.assertIn("module zx81_rom_link (", text)
        self.assertIn("bank_d <= address[13:10]", text)
        for lane in range(producer.ROM_LANES):
            self.assertIn(f'.INIT_FILE("zx81_rom_lane{lane}.mif")) lane{lane}', text)
        self.assertNotIn("MISTRAL_", text)

    def test_blank_and_pattern_mifs(self) -> None:
        self.assertIn("[0..3FF] : 000;", producer.blank_mif())
        data = producer.pattern_bytes(8192)
        self.assertEqual(len(data), 8192)
        self.assertEqual(data, producer.pattern_bytes(8192))
        self.assertGreater(len(set(data)), 200)
        mif = producer.pattern_mif(data[:1024])
        self.assertIn(f"3FF : {data[1023]:03X};", mif)


class EvidenceTests(unittest.TestCase):
    def sta(self, **periods) -> str:
        return PASSING_REPORT + "\n" + clocks_table(**periods)

    def test_clock_evidence_accepts_the_measured_fit(self) -> None:
        evidence = producer.clock_evidence(self.sta(), fit_report())
        self.assertEqual(evidence["system"]["generated_mhz"], 52.224)
        self.assertEqual(evidence["pixel"]["analysed_period_ns"], 13.464)

    def test_clock_analysed_slower_than_required_fails(self) -> None:
        with self.assertRaisesRegex(BuildError, "analyses the system clock at 19.2"):
            producer.clock_evidence(self.sta(system_period="19.2"), fit_report())

    def test_pll_frequency_mismatch_fails(self) -> None:
        fit = fit_report().replace("; 12.288 MHz", "; 12.29 MHz")
        with self.assertRaisesRegex(BuildError, "audio PLL output is 12.29 MHz"):
            producer.clock_evidence(self.sta(), fit)

    def test_timing_miss_fails_the_gate(self) -> None:
        with self.assertRaises(BuildError):
            producer.quartus_timing_summary.validate_timing_report(MISS_REPORT, BuildError)

    def test_fit_evidence_accepts_pinned_blank_lanes(self) -> None:
        evidence = producer.fit_evidence(fit_report())
        self.assertEqual(len(evidence["rom_lanes"]), producer.ROM_LANES)

    def test_fit_evidence_refusals(self) -> None:
        cases = {
            "forbids MLAB": fit_report(mlab="640"),
            "display-plane DSP": fit_report(dsp="4"),
            "ROM lane 0 must be": fit_report(lane_location="M10K_X6_Y73_N0"),
            "ROM lane 0 must be one blank": fit_report(lane_mif="pattern.mif"),
            "shares a ROM lane block": fit_report(extra_ram="M10K_X5_Y80_N0"),
            "more ROM lanes than": fit_report(extra_lane=True),
            "audio output HDMI_MCLK": fit_report(pin_standard="2.5 V"),
        }
        for message, report in cases.items():
            with self.subTest(message), self.assertRaisesRegex(BuildError, message):
                producer.fit_evidence(report)


class NetlistTests(unittest.TestCase):
    def test_post_fit_layout_and_session_display(self) -> None:
        evidence = quartus_vo_evidence.session_display_evidence(vo_netlist(), ROOT)
        layout = hps_ddr_layout(ROOT)
        self.assertEqual(evidence["cfg"], {port: f"0x{value:x}" for port, value in layout.items()})
        self.assertTrue(evidence["read_only"])

    def test_bit_order_is_least_significant_first(self) -> None:
        _, connections = quartus_vo_evidence.instance_connections(vo_netlist())
        self.assertEqual(connections["cmd_data_0"][0], "\\memory|port0|m_read~0_combout")
        self.assertEqual(connections["cmd_data_0"][1], "gnd")

    def test_layout_mismatch_fails(self) -> None:
        port, (_, width) = next(iter(HPS_DDR_CFG_PORTS.items()))
        netlist = vo_netlist(**{port: "{" + ",".join(["vcc"] * width) + "}"})
        with self.assertRaisesRegex(BuildError, f"fpga2sdram {port} is 0x"):
            quartus_vo_evidence.session_display_evidence(netlist, ROOT)

    def test_a_net_never_passes_for_a_constant(self) -> None:
        for port, value in (("cmd_valid_1", "\\memory|port1|go~q "),
                            ("cmd_data_0", "{gnd,gnd,\\x~q ,\\memory|port0|m_read~0_combout }"),
                            ("cfg_axi_mm_select", "{gnd,gnd,gnd,gnd,gnd,\\x~q }")):
            with self.subTest(port), self.assertRaises(BuildError):
                quartus_vo_evidence.session_display_evidence(vo_netlist(**{port: value}), ROOT)

    def test_exactly_one_instance(self) -> None:
        netlist = vo_netlist()
        with self.assertRaisesRegex(BuildError, "exactly one"):
            quartus_vo_evidence.instance_connections(netlist + netlist.replace("\\memory|f2sdram", "\\other"))
        with self.assertRaisesRegex(BuildError, "exactly one"):
            quartus_vo_evidence.instance_connections("module top(); endmodule")


class JobTests(unittest.TestCase):
    def test_step_failure_and_time_cap(self) -> None:
        import tempfile
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            producer._run(["/bin/true"], work, {"PATH": "/usr/bin:/bin"}, work / "ok.log")
            with self.assertRaisesRegex(BuildError, "false failed \\(exit 1\\)"):
                producer._run(["/bin/false"], work, {"PATH": "/usr/bin:/bin"}, work / "fail.log")
            with patch.object(producer, "HEARTBEAT_S", 0.05), patch.object(producer, "COMPILE_TIMEOUT_S", 0.1), \
                    patch("sys.stdout"):
                with self.assertRaisesRegex(BuildError, "sleep exceeded"):
                    producer._run(["/bin/sleep", "5"], work, {"PATH": "/usr/bin:/bin"}, work / "slow.log")

    def test_time_cap_kills_the_step_children(self) -> None:
        import os
        import tempfile
        import time
        from unittest.mock import patch
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            child = work / "child.pid"
            script = f"sleep 30 & echo $! > {child}; wait"
            with patch.object(producer, "HEARTBEAT_S", 0.1), patch.object(producer, "COMPILE_TIMEOUT_S", 0.5), \
                    patch("sys.stdout"):
                with self.assertRaisesRegex(BuildError, "bash exceeded"):
                    producer._run(["/bin/bash", "-c", script], work, {"PATH": "/usr/bin:/bin"}, work / "c.log")
            pid = int(child.read_text())
            for _ in range(50):
                if not _running(pid):
                    break
                time.sleep(0.05)
            else:
                os.kill(pid, 9)
                self.fail("the step's child outlived the time cap")

    def test_sigterm_kills_the_step_children(self) -> None:
        import os
        import signal
        import subprocess
        import tempfile
        import time
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            child = work / "child.pid"
            program = (
                "import sys; sys.path.insert(0, '.'); from pathlib import Path\n"
                "from scripts import build_fes_zx81_quartus as p\n"
                "p.install_termination_handler()\n"
                "try:\n"
                f"    p._run(['/bin/bash', '-c', 'sleep 30 & echo $! > {child}; wait'], Path({str(work)!r}),\n"
                "           {'PATH': '/usr/bin:/bin'}, Path(" + repr(str(work / "t.log")) + "))\n"
                "except p.Terminated as stop:\n"
                "    sys.exit(128 + stop.signum)\n")
            producer_process = subprocess.Popen([sys.executable, "-I", "-c", program], cwd=ROOT,
                                                stdout=subprocess.DEVNULL)
            for _ in range(100):
                if child.exists() and child.read_text().strip():
                    break
                time.sleep(0.05)
            pid = int(child.read_text())
            producer_process.send_signal(signal.SIGTERM)
            self.assertEqual(producer_process.wait(timeout=10), 128 + signal.SIGTERM)
            for _ in range(50):
                if not _running(pid):
                    break
                time.sleep(0.05)
            else:
                os.kill(pid, 9)
                self.fail("the step's child outlived SIGTERM to the producer")

    def test_interrupt_reports_failed(self) -> None:
        from unittest.mock import patch
        import io
        with patch.object(producer, "build", side_effect=KeyboardInterrupt), \
                patch("sys.stderr", new=io.StringIO()) as stderr, \
                patch.object(producer.signal, "signal"):
            self.assertEqual(producer.main([]), 130)
        self.assertIn("build-fes-zx81-quartus: FAILED: interrupted", stderr.getvalue())

    def test_disk_preflight(self) -> None:
        from unittest.mock import patch
        import collections
        usage = collections.namedtuple("usage", "total used free")
        with patch.object(producer.shutil, "disk_usage", return_value=usage(1, 0, 29 * 10**9)):
            with self.assertRaisesRegex(BuildError, "need 30 GB"):
                producer.require_disk(ROOT)


class RecordTests(unittest.TestCase):
    def test_source_roots_cover_every_loaded_producer_module(self) -> None:
        loaded = sorted("scripts/" + name.split(".", 1)[1].replace(".", "/") + ".py"
                        for name in _producer_modules() if name != "scripts")
        self.assertEqual([path for path in loaded if path not in producer.SOURCE_ROOTS], [])
        for path in producer.SOURCE_ROOTS:
            self.assertTrue((ROOT / path).exists(), path)

    def test_record_requires_quartus_execution(self) -> None:
        with self.assertRaisesRegex(BuildError, "controlled functional execution"):
            producer.create_build_record(ROOT, "x", "0" * 40, {}, execution={"toolchain": "oss"})

    def test_manifest_matches_the_oss_interfaces_without_the_socket(self) -> None:
        record = json.dumps({"repository": "https://github.com/fes-system/fes", "revision": "0" * 40,
                             "recipe_sha256": "0" * 64, "tools": {"quartus": "q"},
                             "parameters": {"core_id": "fes.zx81"}}).encode()
        payload = ROOT / producer.ROM_LINK
        from scripts.core_package import _decode_manifest
        rom = {"id": "machine-rom", "role": "firmware", "source_size": 12288, "file": "rom-map.json",
               "size": 1, "sha256": "0" * 64}
        try:
            fields = _decode_manifest(producer.manifest(record, payload, rom), payload.read_bytes())
        except Exception as error:  # noqa: BLE001 - schema details belong to core_package
            self.fail(f"manifest rejected: {error}")
        interfaces = [item["id"] for item in fields["interfaces"]]
        for name in ("fes.media.zx81-tape-write", "fes.persistence.words", "fes.machine.model"):
            self.assertIn(name, interfaces)
        self.assertEqual(fields["abi"], {"id": "fes.computer", "major": 1, "minor": 1})
        self.assertNotIn("fes.expansion.zx81-bus", interfaces)
        self.assertEqual(fields["rom"]["id"], "machine-rom")


def _running(pid: int) -> bool:
    """True while pid exists and is not a zombie: a killed orphan may wait for
    PID 1 to reap it, and os.kill(pid, 0) still succeeds on a zombie."""
    try:
        stat = Path(f"/proc/{pid}/stat").read_text()
    except (FileNotFoundError, ProcessLookupError):
        # Reaped before or while the entry was read (read() can raise ESRCH).
        return False
    return stat[stat.rindex(")") + 2] != "Z"


def _producer_modules() -> set[str]:
    import subprocess
    program = ("import sys; sys.path.insert(0, '.'); import scripts.build_fes_zx81_quartus; "
               "print('\\n'.join(n for n in sys.modules if n.startswith('scripts.')))")
    return set(subprocess.check_output([sys.executable, "-I", "-c", program], cwd=ROOT, text=True).split())


if __name__ == "__main__":
    unittest.main()
