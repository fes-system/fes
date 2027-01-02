"""The executable fit and Verilator use the same board and CPU connections."""
from fractions import Fraction
from hashlib import sha256
import importlib.util
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from boards.de25nano.pcp5 import clocks, fit_boot as boot, fit_shell as fit, lean


class BootTests(unittest.TestCase):
    def test_staged_display_reply_requires_derived_hardware_and_both_records(self):
        source, derived = b"shared display crossing", b"private dual-clock RAM crossing"
        name = "fes_display_cdc.v"
        relative = "fes_mailbox/" + name
        record = {"staged_source_sha256": {relative: fit.sha(derived)},
                  "derivations": {name: {"upstream_sha256": fit.sha(source), "sha256": fit.sha(derived)}}}
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp)
            hps = output / "combined/hps"
            staged = hps / "project" / relative
            staged.parent.mkdir(parents=True)
            staged.write_bytes(derived)
            documents = hps / "inputs.json", output / "snapshot.json"
            for path in documents:
                path.write_text(json.dumps({boot.pc.board.RECORD: record}))
            boot.verify_staged_display_reply(output, name, source, derived)
            staged.write_bytes(source)
            with self.assertRaisesRegex(ValueError, "staged the wrong display reply"):
                boot.verify_staged_display_reply(output, name, source, derived)
            staged.write_bytes(derived)
            for path in documents:
                original = path.read_text()
                path.write_text(original.replace(fit.sha(derived), fit.sha(source), 1))
                with self.assertRaisesRegex(ValueError, "recorded the wrong display reply RTL in " + path.name):
                    boot.verify_staged_display_reply(output, name, source, derived)
                path.write_text(original)

    def test_bringup_uses_the_reviewed_pll_and_real_time_at_rates(self):
        pc = boot.pc
        perf = pc.model_clock(boot.fit.MODEL)
        with clocks.select(pc, 'bringup') as slow:
            time_bases = pc.guest_rates(boot.fit.MODEL)
            self.assertEqual(slow['hz'], 61437908)
            self.assertEqual(fit.sha((boot.HERE / clocks.BRINGUP['pll_ip']).read_bytes()), clocks.BRINGUP['pll_ip_sha256'])
            self.assertEqual(slow['pll_parameters']['gui_output_clock_frequency0'], '61.437908')
            self.assertEqual(slow['pll_parameters']['gui_output_clock_frequency1'], perf['pll_parameters']['gui_output_clock_frequency1'])
            self.assertEqual(slow['parent_sha256'], clocks.BRINGUP['parent_sha256'])
            for name, rate in pc.sealer.GUEST_RATES.items():
                ratio = Fraction(time_bases[name+'_N'], time_bases[name+'_D'])
                self.assertEqual(ratio * slow['clock'], pc.VCO / pc.CLOCKS.AUDIO_C / 256 if name=='AUDIO' else rate)
            self.assertEqual(time_bases['ATA_RESET_CLOCKS'], 615)
        self.assertEqual(pc.model_clock(boot.fit.MODEL), perf)

    def test_target100_uses_the_slowest_divider_above_100mhz_and_same_audio(self):
        pc = boot.pc
        dx = boot.fit.MODEL
        normal_define = pc.MODELS[dx]
        with clocks.select(pc, 'target100') as target:
            self.assertEqual(pc.MODELS[dx], 'PCP5_HIGH_CLOCK')
            self.assertEqual(target['clock'], pc.VCO / 31)
            self.assertGreaterEqual(target['clock'], 100_000_000)
            self.assertLess(pc.VCO / 32, 100_000_000)
            self.assertEqual(target['hz'], 101075269)
            self.assertEqual(target['pll_parameters']['gui_output_clock_frequency1'], '12.287582')
            data = (boot.HERE / clocks.TARGET100['pll_ip']).read_bytes()
            self.assertEqual(fit.sha(data), clocks.TARGET100['pll_ip_sha256'])
            base = (boot.HERE / clocks.BRINGUP['pll_ip']).read_bytes()
            self.assertEqual(data, base.replace(b'>61.437908<', b'>101.075269<'))
            time_bases = pc.guest_rates(dx)
            for name, rate in pc.sealer.GUEST_RATES.items():
                ratio = Fraction(time_bases[name+'_N'], time_bases[name+'_D'])
                self.assertEqual(ratio * target['clock'], pc.VCO / pc.CLOCKS.AUDIO_C / 256 if name=='AUDIO' else rate)
        self.assertEqual(pc.MODELS[dx], normal_define)
        self.assertEqual(clocks.DEFAULT_PROFILE, 'bringup')

    def test_package_rung_keeps_the_vco_and_audio_with_the_high_clock_rtl(self):
        pc = boot.pc
        dx = boot.fit.MODEL
        base = (boot.HERE / clocks.BRINGUP['pll_ip']).read_bytes()
        for name, profile, hz, mhz in (('c41', clocks.C41, 76422764, b'76.422764'),):
            with self.subTest(profile=name), clocks.select(pc, name) as rung:
                self.assertEqual(pc.MODELS[dx], 'PCP5_HIGH_CLOCK')
                self.assertEqual(rung['clock'], pc.VCO / profile['c0'])
                self.assertEqual(rung['hz'], hz)
                self.assertEqual(rung['pll_parameters']['gui_output_clock_frequency0'], mhz.decode())
                self.assertEqual(rung['pll_parameters']['gui_output_clock_frequency1'], '12.287582')
                self.assertEqual(rung['parent_sha256'], profile['parent_sha256'])
                data = (boot.HERE / profile['pll_ip']).read_bytes()
                self.assertEqual(fit.sha(data), profile['pll_ip_sha256'])
                self.assertEqual(data, base.replace(b'>61.437908<', b'>' + mhz + b'<'))
                time_bases = pc.guest_rates(dx)
                for guest, rate in pc.sealer.GUEST_RATES.items():
                    ratio = Fraction(time_bases[guest+'_N'], time_bases[guest+'_D'])
                    self.assertEqual(ratio * rung['clock'], pc.VCO / pc.CLOCKS.AUDIO_C / 256 if guest=='AUDIO' else rate)

    def test_profile_gates_follow_the_clock_period(self):
        self.assertEqual(clocks.VCO_HZ, boot.pc.VCO)
        # The held-bundle cap is min(10 ns, period - 1 ps). Every high-clock
        # profile takes the mailboxes; bring-up keeps the fabric crossings.
        self.assertIn('min(10.0, (floor($machine_period * 1000.0) - 1.0) / 1000.0)',
                      (boot.HERE.parent / 'pc386/pc386-clocks.sdc').read_text())
        expected = {'bringup': (None, False), 'c41': ('PCP5_HIGH_CLOCK', True),
                    'target100': ('PCP5_HIGH_CLOCK', True), 'performance': (None, False)}
        for name, gates in expected.items():
            with self.subTest(profile=name):
                self.assertEqual((clocks.rtl_define(name), clocks.video_mailboxes(name)), gates)

    def test_parent_review_accepts_the_interconnect_name_only(self):
        def digest(data):
            return sha256(data).hexdigest()

        old = clocks.REFERENCE_WINDOW
        new = b'peripheral_subsys_altera_mm_interconnect_1920_ab12cd3'
        parent = b'  ' + old + b' mm_interconnect_4 (\n'
        window = b'module ' + old + b' (input clk); endmodule\n'
        names = SimpleNamespace(PARENT='parent.v', ORIGINAL_SHA256={'reset.v': digest(b'reset')})
        with tempfile.TemporaryDirectory() as temp, \
                patch.dict(clocks.BRINGUP, {'parent_sha256': digest(parent)}), \
                patch.object(clocks, 'REFERENCE_WINDOW_SHA256', digest(window)):
            project = Path(temp)
            candidate_parent = parent.replace(old, new)
            (project / names.PARENT).write_bytes(candidate_parent)
            (project / 'reset.v').write_bytes(b'reset')
            candidate_window = project / clocks.WINDOW_FOLDER / (new.decode() + '.v')
            candidate_window.parent.mkdir(parents=True)
            candidate_window.write_bytes(window.replace(old, new))
            observed = clocks.review_generated_parent(project, names)
            self.assertEqual(observed['parent_sha256'], digest(candidate_parent))
            self.assertEqual(observed['window_module'], new.decode())
            for path, error in ((project / names.PARENT, 'Qsys parent differs'),
                                (candidate_window, 'Qsys window interconnect differs'),
                                (project / 'reset.v', 'generated reset input differs')):
                original = path.read_bytes()
                path.write_bytes(original + b'changed')
                with self.assertRaisesRegex(ValueError, error):
                    clocks.review_generated_parent(project, names)
                path.write_bytes(original)

    def test_routed_machine_and_media_clocks_match_the_selected_profile(self):
        report = ("; fes_machine_pll|machine_pll_outclk0 ; Generated ; 16.277 ; 61.44 MHz ;\n"
                  "; fes_machine_pll|machine_pll_outclk1 ; Generated ; 81.382 ; 12.29 MHz ;\n"
                  "; fes_video_inst|video_clock|iopll_0_outclk0 ; Generated ; 13.468 ; 74.25 MHz ;\n")
        periods = fit.routed_clock_periods(report, 61437908)
        self.assertEqual(len(periods), 3)
        with self.assertRaisesRegex(ValueError, "unexpected period"):
            fit.routed_clock_periods(report, 111904762)
        with self.assertRaisesRegex(ValueError, "missing routed PLL"):
            fit.routed_clock_periods(report.splitlines(keepends=True)[0], 61437908)
        with self.assertRaisesRegex(ValueError, "unexpected period"):
            fit.routed_clock_periods(report.replace("81.382", "80.000"), 61437908)
        self.assertEqual(fit.routed_clock_periods(report.replace("16.277", "9.894"), 101075269)
                         ["fes_machine_pll|machine_pll_outclk0"], 9.894)

    def test_component_checkout_finds_all_synthesizable_cpu_sources(self):
        selected = boot.cpu_files("HEAD")
        rtl = fit.MODULE / "cores/fes-pcp5/rtl"
        self.assertEqual(set(selected), {path.name for path in rtl.glob("*.sv")})
        self.assertIn("pcp5_divide.sv", selected)
        self.assertEqual(selected[:len(boot.AT_FILES)], boot.AT_FILES)

    def test_sim_and_physical_motherboard_equivalence(self):
        path = fit.MODULE / "cores/fes-pcp5/sim/at_system.py"
        spec = importlib.util.spec_from_file_location("pcp5_fit_sim_comparison", path)
        sim = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(sim)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            sim_files = {path.name: path for path in sim.sources(directory / "simulation")}
            self.assertLess(list(sim_files).index("pcp5_fp.sv"), list(sim_files).index("pcp5_exec.sv"))
            pc = fit.pc
            names = ("machine", "system", "at_core", "ata", "rtc", "vga", "vga_scanout", "uart", "io", "port2")
            keys = [pc.DERIVE, pc.BOARD + "pc386/pc386_de25_ata_paged.sv",
                    pc.BOARD + "pc386/pc386_uart_bridge.sv",
                    pc.BOARD + "pc386/pc386_net_bridge.sv",
                    pc.MISTEROSS + "cores/fes-common/rtl/fes_computer_storage.v",
                    *(pc.MISTEROSS + f"cores/fes-pc386/rtl/pc386_{name}.sv" for name in names)]
            sources = {k: (fit.MODULE.parents[1] / k).read_bytes() for k in keys}
            # Use the hardware producer's independent motherboard derivation.
            # The P5 adapter replaces the DX-specific system, CPU and cache.
            files, _, _ = pc.elaboration(sources, "486sx")
            files[pc.DX_READ_CACHE] = b"unused"
            self.assertNotIn("pc386_disk.sv", sim_files)
            self.assertNotIn("pc386_presenter.sv", sim_files)
            self.assertNotIn("pc386_snapshot.sv", sim_files)
            dma = "cores/fes-common/rtl/fes_dma8237.sv"
            self.assertIn(dma, pc.sealer.MACHINE_SOURCES)
            self.assertEqual(sim_files[Path(dma).name], fit.MODULE / dma)
            self.assertNotIn("pc386_dma2_registers.sv", sim_files)
            cpu = {"pcp5_at_cpu.sv": sim_files["pcp5_at_cpu.sv"].read_bytes()}
            digests = {}

            def elaborate(_, files, model, old_declaration):
                self.assertNotIn(fit.pc.DX_READ_CACHE, files)
                self.assertNotIn(b"shell_stimulus", old_declaration)
                self.assertIn(b"(* blackbox *) module pcp5_at_cpu #(", files["pcp5_at_cpu_decl.sv"])
                for name, digest in digests.items():
                    self.assertEqual(fit.sha(sim_files[name].read_bytes()), digest, name)
                return b"  pcp5_at_cpu #()", {}

            boot.boot_netlist(sources, files, fit.MODEL, b"module fes_i486dx_cpu #(parameter X=0)(input logic clk\n);\nendmodule\n",
                              connect=sim.at_machine.connect, bus=sim.at_machine.CONNECTION.read_bytes(), core=cpu,
                              lean_configure=lean.configure, elaborate=elaborate, derivations=digests)
            self.assertEqual(set(digests), {"pc386_system.sv", "pc386_machine.sv", "pc386_rtc.sv",
                                            "pc386_at_core.sv", "pc386_ata.sv",
                                            "pc386_uart.sv", "pc386_io.sv", "pc386_port2.sv",
                                            "pc386_uart_bridge.sv", "pc386_net_bridge.sv",
                                            "fes_computer_storage.v", "pc386_de25_ata_paged.sv",
                                            "pc386_vga.sv", "pc386_vga_scanout.sv"})

    def test_at_system_enables_status_ring_and_injects_input_com_on_default_disk(self):
        path = fit.MODULE / "cores/fes-pcp5/sim/at_system.py"
        spec = importlib.util.spec_from_file_location("pcp5_at_system_test", path)
        at_system = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(at_system)

        cases = (
            ("default production ROM", [], True),
            ("--fes-bios boot", ["--fes-bios", "boot"], True),
            ("explicit --disk", None, False),
        )
        for label, argv, expect_fixture in cases:
            with self.subTest(case=label), tempfile.TemporaryDirectory() as temp:
                temp_dir = Path(temp)
                base_disk = temp_dir / "freedos.img"
                augmented_disk = temp_dir / "machine/disk.img"
                custom_disk = (temp_dir / "custom.img").resolve()
                cli = ["at_system.py", *(["--disk", str(custom_disk)] if argv is None else argv)]
                fake_bios = SimpleNamespace(simulation_rom=lambda *_: temp_dir / "fes-at.hex")

                with (patch("sys.argv", cli),
                      patch.object(at_system.sim, "OUTPUT", temp_dir),
                      patch.object(at_system, "sources", return_value=()),
                      patch.object(at_system.sim, "verilator_supports_procassinit", return_value=False),
                      patch.object(at_system.sim, "verilate") as mock_verilate,
                      patch.object(at_system.sim.firmware, "images", return_value=()),
                      patch.object(at_system.sim.firmware, "write_rom_hex"),
                      patch.object(at_system.build.sealer, "check_rom"),
                      patch.object(at_system.board, "at_bios", return_value=fake_bios),
                      patch.object(at_system.sim.freedos, "image", return_value=base_disk),
                      patch.object(at_system.sim, "fixture_with", return_value=augmented_disk) as mock_fixture,
                      patch.object(at_system.subprocess, "call", return_value=0) as mock_call):
                    self.assertEqual(at_system.main(), 0)

                parameters = mock_verilate.call_args.args[7]
                self.assertEqual(parameters["STATUS_RING"], "1'b1")
                if expect_fixture:
                    mock_fixture.assert_called_once()
                    self.assertEqual(mock_fixture.call_args.args[1:], ("machine", "input_test.asm", "INPUT.COM", base_disk))
                    expected_disk = augmented_disk
                else:
                    mock_fixture.assert_not_called()
                    expected_disk = custom_disk
                command = mock_call.call_args.args[0]
                self.assertEqual(command[command.index("--disk") + 1], expected_disk)

    def test_stage_calls_machine_board_component_files_without_native_kwarg(self):
        pc = boot.pc
        board = pc.board.delegate
        repo_root = board.ROOT
        paths = {
            board.BOARD + "display/build.py",
            *(board.BOARD + "shared-rtl/" + name for name in board.SHELL_FILES),
            board.COMMON + "rtl/fes_display_cdc.v",
            board.COMMON + "rtl/fes_build_id_rom.v",
            *(board.COMMON + "generated/" + name
              for name in ("fes_computer.vh", "fes_application.vh", "fes_display_plane.vh")),
            board.BOARD + "shared-rtl/generated/fes_firmware_upload.vh",
            board.BOARD + "shared-rtl/generated/fes_de25_computer.vh",
            *(board.BOARD + "scanout/" + name
              for name in ("fes_de25_min_session_display.v", "fes_de25_min_scanout.v", "generated/fes_de25_scanout.vh")),
        }
        sources = {path: (repo_root / path).read_bytes() for path in paths}
        standard_v = (fit.MODULE / "boards/de25nano/pc386/fes_de25_pc386_standard.v").read_bytes()
        observed = {}

        with tempfile.TemporaryDirectory() as temp:
            temp_dir = Path(temp)
            output = temp_dir / "out"
            output.mkdir()
            args = SimpleNamespace(
                revision="HEAD", vendor_archive=temp_dir / "vendor.tgz",
                cache_root=temp_dir / "cache", output=output, seed=2, replay=None, clock="c41",
            )

            def fake_prepare(prepared_spec, archive, out, revision=None, model=None, **_):
                files, derived, _ = board.component_files(prepared_spec, sources, model=model)
                observed["files"] = files
                observed["derived"] = derived
                hps = out / "combined/hps"
                mailbox = hps / "project/fes_mailbox"
                mailbox.mkdir(parents=True, exist_ok=True)
                (mailbox / "pc386_system.v").write_bytes(b"module pc386_system; endmodule\n")
                cdc = "fes_display_cdc.v"
                (mailbox / cdc).write_bytes(files[cdc])
                record = {board.RECORD: {
                    "staged_source_sha256": {"fes_mailbox/" + cdc: derived[cdc]["sha256"]},
                    "derivations": {cdc: derived[cdc]},
                }}
                for path in (hps / "inputs.json", out / "snapshot.json"):
                    path.write_text(json.dumps(record))
                return out, None, None, None

            with clocks.select(pc, "c41"), \
                    patch.object(pc, "authenticate_front_end"), \
                    patch.object(pc, "component_files", return_value=(
                        {"fes_de25_pc386_standard.v": standard_v, "fes_de25_pc386_standard_hw.tcl": b""},
                        {"pc386_system.v": {}},
                    )), \
                    patch.object(board, "prepare", side_effect=fake_prepare):
                boot.stage(args, "c41", None)

            receipt = json.loads((output / "shell-fit.json").read_text())
        self.assertEqual(receipt["clock_profile"], "c41")
        cdc_info = observed["derived"]["fes_display_cdc.v"]
        self.assertNotEqual(cdc_info["sha256"], cdc_info["upstream_sha256"])

    def test_pcp5_component_files_disables_mlab_to_m20k(self):
        from boards.de25nano.pcp5 import build as pcp5_build

        fake_boot = {"core": {}, "connect": None, "bus": b"", "adaptor": b"", "lean_source": b"",
                     "lean_configure": None, "fp_derivations": {}}
        seen = []

        def fake_component_files(sources, model=None, *, mlab_to_m20k=None):
            seen.append((model, mlab_to_m20k))
            return {"pc386_system.v": b""}, {"pc386_system.v": {}}

        with patch.object(pcp5_build, "boot_selection", return_value=fake_boot), \
                patch.object(pcp5_build, "video_mailboxes", return_value=None), \
                patch.object(pcp5_build.pc, "component_files", side_effect=fake_component_files), \
                patch.object(pcp5_build.fit_boot, "add_core", side_effect=lambda files, derived, *a, **kw: (files, derived)):
            pcp5_build.component_files({}, pcp5_build.MODEL)
        self.assertEqual(seen, [(pcp5_build.AT_MODEL, False)])


if __name__ == "__main__":
    unittest.main()
