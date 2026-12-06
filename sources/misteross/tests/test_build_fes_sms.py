from __future__ import annotations

import hashlib
import copy
import io
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from contextlib import ExitStack, redirect_stdout
from types import SimpleNamespace
from unittest.mock import patch
from tests.producer_fixture import clean_module, init_source, EXECUTION, FakeInvocation
from pathlib import Path

from scripts.build_fes_sms import (
    BuildError as QuartusBuildError,
    OUTPUT_RELATIVE as QUARTUS_OUTPUT,
    PINNED_INPUTS as QUARTUS_PINNED_INPUTS,
    SYSTEMVERILOG_SOURCES,
    VERILOG_SOURCES,
    _manifest,
    project_qsf,
    require_clocks,
    validate_timing_report,
)
from scripts.build_fes_sms_oss import (
    OUTPUT_RELATIVE as OSS_OUTPUT,
    PINNED_INPUTS as OSS_PINNED_INPUTS,
    PLACER_QOR_BUDGET,
    PLACER_SEEDS,
    PLACER_TIMING_WEIGHTS,
    RTL_SOURCES as OSS_RTL_SOURCES,
    SEED,
    SMS_GPU_ARCHITECTURES,
    SMS_GPU_BACKEND,
    SMS_TOOLCHAIN_LOCK,
    SMS_TOOLCHAIN_ROOT,
    build_commands,
    create_build_record,
)
from scripts import build_fes_sms_oss as sms_oss
from scripts.lockfile import load_lock
from tests.quartus_timing_fixture import assert_timing_gate


ROOT = Path(__file__).resolve().parents[1]
GENERATOR = ROOT / "cores/fes-sms/diagnostic/generate.py"


class BuildFesSmsTests(unittest.TestCase):
    def test_quartus_version_text_is_main_text_derived_from_the_core_lock(self) -> None:
        import hashlib
        import json
        import os
        import tempfile
        from unittest.mock import patch

        from scripts import build_fes_sms as producer

        lock = producer.quartus_lock(ROOT)
        self.assertEqual(lock.path, "cores/fes-sms/quartus.lock")
        self.assertIn(producer.QUARTUS_LOCK, producer.PINNED_INPUTS)
        qsf = producer.project_qsf(ROOT, ROOT / producer.OUTPUT_RELATIVE / "project", "0" * 32)
        self.assertIn('\nset_global_assignment -name LAST_QUARTUS_VERSION "17.0.2 Lite Edition"\n', qsf)
        self.assertEqual(
            producer.project_qpf(lock), 'QUARTUS_VERSION = "17.0";\nPROJECT_REVISION = "top";\n'
        )
        record = producer.create_build_record(
            ROOT, "https://github.com/DeanoC/misteross.git", "0" * 40, {"quartus_sh": "fixture"}
        )
        self.assertEqual(json.loads(record)["parameters"]["compiler"], "quartus-17.0.2")
        self.assertNotIn(b"quartus.lock", record)
        with tempfile.TemporaryDirectory() as temporary:
            fake = Path(temporary) / "quartus_sh"
            fake.write_bytes(b"fake quartus_sh")
            with patch.object(producer, "locate_quartus",
                              return_value=(Path(temporary), fake, lock.version)) as located, \
                    patch.dict(os.environ, {"QUARTUS_ROOTDIR": temporary}):
                _, quartus_sh, version, identity = producer.authenticate_quartus(ROOT)
            located.assert_called_once_with(temporary, ROOT, lock)
        self.assertEqual(quartus_sh, fake)
        self.assertEqual(version, "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition")
        self.assertEqual(
            identity, "version=17.0.2; sha256=" + hashlib.sha256(b"fake quartus_sh").hexdigest()
        )
        self.assertEqual(producer.toolchain_label(lock, identity), f"Quartus Prime Lite 17.0.2 ({identity})")

    def test_quartus_timing_requires_audio_clock(self) -> None:
        with self.assertRaisesRegex(QuartusBuildError, "12.288 MHz audio clock"):
            require_clocks("52.224 MHz system clock\n74.25 MHz pixel clock")
        require_clocks("52.224 MHz system clock\n74.25 MHz pixel clock\n12.288 MHz audio clock")

    def test_quartus_timing_gate_requires_every_clock_analysed(self) -> None:
        assert_timing_gate(self, validate_timing_report, QuartusBuildError)

    def test_make_entrypoints_use_both_recipes(self) -> None:
        for target, recipe in (
            ("build-fes-sms", "scripts/build_fes_sms_oss.py"),
            ("build-fes-sms-quartus", "scripts/build_fes_sms.py"),
        ):
            result = subprocess.run(
                ["make", "-n", target],
                cwd=ROOT,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(
                result.stdout.strip(),
                f'python3 {recipe} --root "{ROOT}"',
            )

    def test_simulation_entrypoint_is_default_machine_check(self) -> None:
        result = subprocess.run(
            ["make", "-n", "sim-fes-sms"],
            cwd=ROOT,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("sms_machine", result.stdout)
        self.assertIn("sms_vdp", result.stdout)
        self.assertIn("sms_psg", result.stdout)
        self.assertIn("fes_audio_output", result.stdout)
        self.assertNotIn("sms_hdmi_i2s", result.stdout)
        self.assertIn("fes-sms-machine", result.stdout)
        self.assertIn("fes-sms-vdp", result.stdout)
        self.assertIn("fes-sms-psg", result.stdout)
        self.assertIn("fes-audio-output", result.stdout)
        self.assertIn("fes-sms-gp", result.stdout)
        self.assertIn("stream-exchanges.json", result.stdout)
        self.assertIn("ENABLE_MEDIA_STREAM=1", result.stdout)
        self.assertNotIn("FES_SMS_OSS", result.stdout)
        self.assertNotIn("fes-sms-machine-oss", result.stdout)
        self.assertNotIn("build_fes_sms_oss", result.stdout)

    def test_oss_simulation_entrypoint_compiles_conditional_branches(self) -> None:
        result = subprocess.run(
            ["make", "-n", "sim-fes-sms-oss"],
            cwd=ROOT,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("-DFES_SMS_OSS=1", result.stdout)
        self.assertIn("-DFES_COLECO_OSS=1", result.stdout)
        self.assertIn('-CFLAGS "-DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1"', result.stdout)
        self.assertIn("fes-sms-machine-oss", result.stdout)
        self.assertNotIn("build_fes_sms_oss", result.stdout)

    def test_oss_toolchain_entrypoint_selects_sms_lock(self) -> None:
        result = subprocess.run(
            ["make", "-n", "toolchain-fes-sms"],
            cwd=ROOT,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("FES_TOOLCHAIN_LOCKFILE=", result.stdout)
        self.assertIn("toolchain.lock", result.stdout)
        self.assertNotIn("toolchains/fes-sms.lock", result.stdout)
        self.assertNotIn("toolchains/registered-memory.lock", result.stdout)
        self.assertIn("FES_TOOLCHAIN_ROOT=", result.stdout)
        self.assertIn("build/toolchain/fes-sms", result.stdout)
        self.assertIn("FES_TOOLCHAIN_GPU_ROUTER=HIP", result.stdout)
        self.assertIn("FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201'", result.stdout)

    def test_oss_commands_use_dual_defines_and_sms_lock(self) -> None:
        yosys, nextpnr = build_commands(
            ROOT,
            ROOT / OSS_OUTPUT,
            "00112233445566778899aabbccddeeff",
            {"yosys": Path("/tmp/yosys"), "nextpnr-mistral": Path("/tmp/nextpnr-mistral")},
        )
        program = yosys[2]
        self.assertIn("sms_machine.sv", program)
        self.assertIn("sms_vdp.sv", program)
        self.assertIn("sms_psg.sv", program)
        self.assertIn("fes_audio_output.v", program)
        self.assertIn("fes_audio_i2s.v", program)
        self.assertIn("coleco_system_pll.v", program)
        self.assertNotIn("sms_hdmi_i2s.v", program)
        self.assertIn("sms_video_720p.v", program)
        self.assertIn("cores/fes-sms/rtl/top.v", program)
        self.assertIn("tv80_core.v", program)
        self.assertIn("coleco_vdp.sv", program)
        self.assertIn("coleco_dpram.v", program)
        self.assertIn("-DFES_SMS_OSS=1", program)
        self.assertIn("-DFES_SMS_ROM_LINK=1", program)
        self.assertIn("sms_rom_link.v", program)
        self.assertIn("-DFES_COLECO_OSS=1", program)
        self.assertIn("-DTV80_REFRESH=1", program)
        self.assertIn("synth_intel_alm -nolutram -nodsp -top top", program)
        self.assertNotIn("coleco_machine.sv", program)
        self.assertNotIn("sg1000_machine.sv", program)
        self.assertNotIn("coleco_reset_rom", program)
        self.assertEqual(SEED, 3)
        self.assertEqual(nextpnr[nextpnr.index("--seed") + 1], str(SEED))
        self.assertEqual(nextpnr[nextpnr.index("--placer-heap-timingweight") + 1], "1000")
        self.assertEqual(nextpnr[nextpnr.index("--placer-heap-critexp") + 1], "5")
        self.assertEqual(nextpnr[nextpnr.index("--router") + 1], "gpu")
        self.assertIn("--timing-allow-fail", nextpnr)
        self.assertNotIn("--tmg-ripup", nextpnr)
        joined = " ".join(nextpnr)
        self.assertIn("cores/fes-sms/constraints-oss.qsf", joined)
        self.assertIn("cores/fes-sms/clocks-oss.sdc", joined)
        self.assertNotIn("cores/fes-sms/clocks.sdc", joined)
        self.assertEqual(SMS_TOOLCHAIN_LOCK, "cores/fes-sms/toolchain.lock")
        self.assertEqual(SMS_TOOLCHAIN_ROOT, "build/toolchain/fes-sms")
        self.assertIn(SMS_TOOLCHAIN_LOCK, OSS_PINNED_INPUTS)
        pins = load_lock(ROOT / SMS_TOOLCHAIN_LOCK)
        from scripts.build_fes_coleco_oss import COLECO_TOOLCHAIN_LOCK
        from scripts import pnr_recipe
        self.assertNotEqual(SMS_TOOLCHAIN_LOCK, COLECO_TOOLCHAIN_LOCK)
        self.assertEqual(pnr_recipe.lock_path(ROOT, "fes.sms"), ROOT / SMS_TOOLCHAIN_LOCK)
        self.assertEqual(pins["nextpnr"].commit, pnr_recipe.nextpnr_pin("fes.sms"))
        self.assertEqual(
            [line.strip() for line in
             (ROOT / "cores/fes-sms/clocks-oss.sdc").read_text().splitlines()
             if line.strip() and not line.lstrip().startswith("#")],
            ["create_clock -name FPGA_CLK1_50 -period 20.000 [get_ports {FPGA_CLK1_50}]"],
        )
        sms_pins = (ROOT / "cores/fes-sms/constraints-oss.qsf").read_text(encoding="utf-8")
        coleco_pins = (ROOT / "cores/fes-coleco/constraints-oss.qsf").read_text(encoding="utf-8")
        self.assertNotEqual(sms_pins, coleco_pins)
        self.assertIn("HDMI_I2S0", sms_pins)
        self.assertIn("PIN_T13", sms_pins)
        self.assertIn("HDMI_MCLK", sms_pins)
        self.assertIn("PIN_U11", sms_pins)
        self.assertIn("HDMI_LRCLK", sms_pins)
        self.assertIn("PIN_T11", sms_pins)
        self.assertIn("HDMI_SCLK", sms_pins)
        self.assertIn("PIN_T12", sms_pins)
        self.assertNotIn("HDMI_I2S0", coleco_pins)
        global_pins = load_lock(ROOT / "toolchain.lock")
        self.assertEqual(global_pins["yosys"].commit, "d273c1cb774f70d58c890745ac1b7dd106d32a26")
        self.assertEqual(global_pins["nextpnr"].commit, "9128800fa6e77c4138088a7107a95376ba47ff15")
        record = create_build_record(
            ROOT,
            "https://example.invalid/misteross.git",
            "a" * 40,
            {"yosys": "test"}, execution=EXECUTION,
        )
        self.assertIn(f'"seed":{SEED}'.encode(), record)
        self.assertEqual(PLACER_QOR_BUDGET, len(PLACER_SEEDS) * len(PLACER_TIMING_WEIGHTS))
        self.assertGreater(PLACER_QOR_BUDGET, len(PLACER_SEEDS))
        self.assertIn(f'"placer_qor_budget":{PLACER_QOR_BUDGET}'.encode(), record)
        self.assertIn(b'"router":"gpu"', record)
        self.assertIn(b'"gpu_backend":"hip"', record)
        self.assertIn(SMS_GPU_ARCHITECTURES.encode(), record)
        self.assertEqual(SMS_GPU_BACKEND, "hip")
        self.assertIn("cores/fes-sms/rtl/top.v", OSS_RTL_SOURCES)
        self.assertIn("cores/fes-sms/rtl/sms_machine.sv", OSS_RTL_SOURCES)
        self.assertIn("cores/fes-common/rtl/fes_z80_ce.sv", OSS_RTL_SOURCES)

    def test_quartus_project_reuses_coleco_sibling_modules(self) -> None:
        qsf = project_qsf(ROOT, ROOT / QUARTUS_OUTPUT / "project", "00112233445566778899aabbccddeeff")
        self.assertIn('VERILOG_MACRO "QUARTUS=1"', qsf)
        self.assertIn('VERILOG_MACRO "FES_SMS_BUILD_ID=', qsf)
        self.assertIn("cores/fes-sms/rtl/sms_machine.sv", qsf)
        self.assertIn("cores/fes-common/rtl/fes_z80_ce.sv", qsf)
        self.assertIn("cores/fes-sms/rtl/sms_vdp.sv", qsf)
        self.assertIn("cores/fes-sms/rtl/sms_psg.sv", qsf)
        self.assertIn("cores/fes-common/rtl/fes_audio_output.v", qsf)
        self.assertIn("cores/fes-coleco/rtl/coleco_system_pll.v", qsf)
        self.assertNotIn("cores/fes-sms/rtl/sms_hdmi_i2s.v", qsf)
        self.assertIn("cores/fes-sms/rtl/sms_video_720p.v", qsf)
        self.assertIn("cores/fes-sms/rtl/top.v", qsf)
        self.assertIn("cores/fes-common/rtl/tv80/tv80_core.v", qsf)
        self.assertIn("cores/fes-common/rtl/coleco_vdp.sv", qsf)
        self.assertIn("cores/fes-common/rtl/fes_computer_gp.v", qsf)
        self.assertNotIn("VHDL_FILE", qsf)
        self.assertNotIn("coleco_reset_rom", qsf)
        self.assertNotIn("coleco_machine.sv", qsf)
        self.assertNotIn("sg1000_machine.sv", qsf)
        self.assertNotIn("fes.mastersystem", qsf)
        for relative in (*VERILOG_SOURCES, *SYSTEMVERILOG_SOURCES):
            self.assertIn(relative, QUARTUS_PINNED_INPUTS)
        self.assertTrue(all("reset_rom" not in item for item in QUARTUS_PINNED_INPUTS))

    def test_machine_uses_sms_map_int_and_mode4_vdp(self) -> None:
        machine = (ROOT / "cores/fes-sms/rtl/sms_machine.sv").read_text(encoding="utf-8")
        vdp = (ROOT / "cores/fes-sms/rtl/sms_vdp.sv").read_text(encoding="utf-8")
        self.assertIn("sms_vdp", machine)
        self.assertIn(".SYSTEM_CLOCK_HZ(52_224_000)", machine)
        self.assertIn("sms_psg", machine)
        self.assertIn("8'h7e", (ROOT / "cores/fes-sms/rtl/sms_psg.sv").read_text(encoding="utf-8"))
        self.assertIn("8'h7f", (ROOT / "cores/fes-sms/rtl/sms_psg.sv").read_text(encoding="utf-8"))
        top = (ROOT / "cores/fes-sms/rtl/top.v").read_text(encoding="utf-8")
        self.assertIn("fes_audio_output", top)
        self.assertIn("coleco_system_pll", top)
        self.assertIn(".hold(exec_reset)", top)
        self.assertIn(".ENABLE_AUDIO(1)", top)
        self.assertNotIn("sms_hdmi_i2s", top)
        self.assertIn("HDMI_I2S0", top)
        self.assertIn("sms_mode4_vdp", vdp)
        self.assertIn("coleco_vdp", vdp)
        self.assertIn("cram [0:31]", vdp)
        self.assertIn("sms_rom_link", machine)
        self.assertIn("coleco_dpram", machine)
        self.assertIn("ADDRWIDTH(13)", machine)
        self.assertIn("NUMWORDS(8192)", machine)
        self.assertIn("15'h7fff", machine)
        self.assertIn("cpu_addr[12:0]", machine)
        self.assertIn("2'b11", machine)
        self.assertIn("port_dc", machine)
        self.assertIn("port_dd", machine)
        self.assertIn(".INT_n(vdp_irq_n)", machine)
        self.assertIn(".NMI_n(1'b1)", machine)
        self.assertNotIn("coleco_reset_rom", machine)
        self.assertNotIn("JP 0x8000", machine)
        self.assertNotIn("fes.mastersystem", machine)

    def test_rom_link_top_selects_mailbox_without_blob_media(self) -> None:
        top = (ROOT / "cores/fes-sms/rtl/top.v").read_text(encoding="utf-8")
        rom_link_mailbox = top.split("`ifdef FES_SMS_ROM_LINK", 1)[1].split("`else", 1)[0]
        self.assertIn(".ENABLE_MEDIA_BLOB(0)", rom_link_mailbox)
        self.assertIn(".ENABLE_AUDIO(1)", top)
        self.assertIn("ENABLE_MEDIA_STREAM(1)", top)

    def test_manifest_carries_sms_identity(self) -> None:
        record = (
            b'{"format":1,"repository":"https://github.com/DeanoC/misteross.git",'
            b'"revision":"' + (b"a" * 40) + b'","recipe":"scripts/build_fes_sms.py",'
            b'"recipe_sha256":"' + (b"b" * 64) + b'","abi_definition":"x",'
            b'"abi_definition_sha256":"' + (b"c" * 64) + b'","dependencies":{},'
            b'"tools":{},"parameters":{}}'
        )
        evidence = {"build_id": "d" * 32, "rbf": {"size": 16, "sha256": "e" * 64}}
        manifest = _manifest(
            record,
            evidence,
            "https://github.com/DeanoC/misteross.git",
            "a" * 40,
            "Quartus Prime Lite 17.0.2",
        )
        self.assertIn(b'id = "fes.sms"', manifest)
        self.assertIn(b"FES Master System", manifest)
        self.assertIn(b'version = "1.4.0"', manifest)
        self.assertIn(b'id = "fes.audio.pcm-s16-stereo-48k"', manifest)
        self.assertIn(b"fes.simple-computer", manifest)
        self.assertIn(b'id = "fes.media.blob-stream"', manifest)
        self.assertIn(b"fes.media.blob", manifest)
        self.assertNotIn(b"fes.coleco", manifest)
        self.assertNotIn(b"fes.sg1000", manifest)
        self.assertNotIn(b"fes.mastersystem", manifest)
        self.assertNotIn(b"recipe = ", manifest)

    def test_docs_record_quartus_and_oss_recipes(self) -> None:
        readme = (ROOT / "cores/fes-sms/README.md").read_text(encoding="utf-8")
        architecture = (ROOT / "docs/architecture/cores-z80.md").read_text(encoding="utf-8")
        root_readme = (ROOT / "README.md").read_text(encoding="utf-8")
        for text in (readme, architecture, root_readme):
            self.assertIn("fes-sms", text)
            self.assertIn("fes.sms", text)
            self.assertIn("build-fes-sms-quartus", text)
            self.assertIn("build-fes-sms", text)
            self.assertIn("sim-fes-sms", text)
            self.assertIn("sim-fes-sms-oss", text)
            self.assertIn("fes.simple-computer", text)
            self.assertRegex(text, r"(not `fes\.mastersystem`|Do not use `fes\.mastersystem`)")
        self.assertNotIn("/home/deano/", readme)
        self.assertIn("Quartus", readme)
        self.assertIn("8 KiB", readme)
        self.assertIn("32 KiB", readme)
        self.assertIn("ROM map", readme)
        self.assertIn("FES_COLECO_OSS", readme)
        self.assertIn("Mode 4", readme)
        self.assertIn("SN76489", readme)
        self.assertIn("0x7E", readme)
        self.assertIn("I2S", readme)
        for text in (readme, architecture, root_readme):
            self.assertIn("first-pass", text)
            self.assertIn("HeAP 1000", text)
        self.assertIn("d273c1cb", readme)
        self.assertIn("package-only", readme.lower())
        self.assertIn("outside the first-party catalog", readme.lower())
        self.assertNotIn("remain later jobs", readme.lower())
        sms_architecture = architecture[
            architecture.index("## FES Master System"):architecture.index("## Standalone Pong")
        ]
        for text in (readme, sms_architecture):
            self.assertIn("CFG_ASYNC_READ=0", text)
            self.assertIn("two system clocks", text)
            self.assertIn("expected_async_read=0", text)
            self.assertIn("asynchronous M10K", text)
        self.assertIn("reject_async_m10k_reads", readme)

    def test_diagnostic_is_reproducible_and_enters_at_reset(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "mode4.rom"
            preview = Path(directory) / "mode4.ppm"
            first = subprocess.run(
                [sys.executable, str(GENERATOR), "--output", str(output), "--preview", str(preview)],
                cwd=ROOT,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                check=False,
            )
            self.assertEqual(first.returncode, 0, first.stderr)
            data = output.read_bytes()
            self.assertEqual(data[0], 0xF3)
            self.assertEqual(data[4:7], bytes((0xC3, 0x00, 0x40)))  # JP 4000
            self.assertIn(b"\x31\xf0\xdf", data)  # LD SP,DFF0
            self.assertIn(b"\x32\x00\xc0", data)
            self.assertIn(b"\xd3\x7f", data)
            self.assertIn(b"\xd3\x7e", data)
            self.assertGreater(len(data), 16384)
            self.assertLessEqual(len(data), 32768)
            self.assertNotEqual(data[0x4000], 0xFF)
            self.assertIn(bytes((0x76, 0x18, 0xFD)), data)
            digest = hashlib.sha256(data).hexdigest()
            second = Path(directory) / "again.rom"
            subprocess.run(
                [sys.executable, str(GENERATOR), "--output", str(second)],
                cwd=ROOT,
                check=True,
            )
            self.assertEqual(second.read_bytes(), data)
            self.assertEqual(hashlib.sha256(second.read_bytes()).hexdigest(), digest)
            too_small = subprocess.run(
                [sys.executable, str(GENERATOR), "--output", str(Path(directory) / "bad.rom"),
                 "--pad-to", "16384"],
                cwd=ROOT,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(too_small.returncode, 0)
            self.assertIn("32768", too_small.stderr)
            padded = Path(directory) / "padded.rom"
            subprocess.run(
                [sys.executable, str(GENERATOR), "--output", str(padded), "--pad-to", "32768"],
                cwd=ROOT,
                check=True,
            )
            self.assertEqual(padded.read_bytes(), data + b"\xff" * (32768 - len(data)))
            self.assertTrue(preview.is_file())
            self.assertGreater(preview.stat().st_size, 1000)
            header, _, pixels = preview.read_bytes().partition(b"\n255\n")
            self.assertEqual(header, b"P6\n1280 720")
            self.assertEqual(len(pixels), 1280 * 720 * 3)

            def ppm_at(x: int, y: int) -> tuple[int, int, int]:
                offset = (y * 1280 + x) * 3
                return (pixels[offset], pixels[offset + 1], pixels[offset + 2])

            # Logical (4,0) is an opaque plus pixel (white); (0,0) is transparent (black).
            self.assertEqual(ppm_at(393, 168), (255, 255, 255))
            self.assertEqual(ppm_at(385, 168), (0, 0, 0))
            self.assertNotEqual(ppm_at(393, 168), (0, 255, 64))
            hil = Path(directory) / "hil.rom"
            subprocess.run(
                [sys.executable, str(GENERATOR), "--output", str(hil), "--interactive"],
                cwd=ROOT,
                check=True,
            )
            hil_data = hil.read_bytes()
            self.assertEqual(hil_data[4:7], bytes((0xC3, 0x00, 0x40)))
            self.assertGreater(len(hil_data), 16384)
            self.assertNotIn(bytes((0x76, 0x18, 0xFD)), hil_data)
            self.assertTrue(any(hil_data[i] == 0xC3 and hil_data[i + 2] == 0x40
                                for i in range(0x4000, len(hil_data) - 2)))

    def test_published_stream_pin_and_required_interface(self) -> None:
        pin = (ROOT / "docs/contracts/MISTER-PACKAGES-PIN.txt").read_text(encoding="utf-8")
        self.assertIn("c8c8dfd1fcb0503ac92baf6b365d93e8d26a0854", pin)
        fixtures = (ROOT / "cores/fes-sms/generated/stream-exchanges.json").read_bytes()
        self.assertEqual(
            hashlib.sha256(fixtures).hexdigest(),
            "3b186ea15c6cbed8c682f09c7a17824a03afaefae12d264ae17282461d8e854f",
        )
        contract = (ROOT / "docs/contracts/media-stream-1.0.md").read_bytes()
        self.assertEqual(
            hashlib.sha256(contract).hexdigest(),
            "aed93f66983d6edf09d4f1ea926027ebc700e95af266ae3872a2840aec9a79cb",
        )
        header = (ROOT / "cores/fes-sms/generated/fes_simple_computer.vh").read_bytes()
        # Shared FES regeneration adds DDR/session-display definitions while
        # retaining the published media-stream contract and exchange fixtures.
        header_sha256 = "e6828a75c8edcfa947ee55e33e0223a629b0ad9b0463b2f584f20d8224c77ab2"
        self.assertEqual(
            hashlib.sha256(header).hexdigest(),
            header_sha256,
        )
        self.assertIn(f"fes_simple_computer.vh sha256 {header_sha256}", pin)
        top = (ROOT / "cores/fes-sms/rtl/top.v").read_text(encoding="utf-8")
        self.assertIn("ENABLE_MEDIA_STREAM(1)", top)
        gp = (ROOT / "cores/fes-common/rtl/fes_computer_gp.v").read_text(encoding="utf-8")
        self.assertIn("if (!ENABLE_MEDIA_STREAM || media_open)", gp)
        from scripts.build_fes_sms_oss import _manifest as oss_manifest_fn

        record = (
            b'{"format":1,"repository":"https://github.com/DeanoC/misteross.git",'
            b'"revision":"' + (b"a" * 40) + b'","recipe":"scripts/build_fes_sms_oss.py",'
            b'"recipe_sha256":"' + (b"b" * 64) + b'","abi_definition":"x",'
            b'"abi_definition_sha256":"' + (b"c" * 64) + b'","dependencies":{},'
            b'"tools":{},"parameters":{}}'
        )
        evidence = {
            "build_id": "d" * 32,
            "rbf": {"size": 16, "sha256": "e" * 64},
            "rom": {"id": "cartridge-rom", "role": "cartridge", "source_size": 32768,
                    "file": "rom-map.json", "size": 123, "sha256": "f" * 64},
        }
        oss = oss_manifest_fn(
            record,
            evidence,
            "https://github.com/DeanoC/misteross.git",
            "a" * 40,
            {"yosys": "test"},
        )
        self.assertIn(b'format = 3', oss)
        self.assertIn(b'id = "cartridge-rom"', oss)
        self.assertIn(b'version = "1.4.0"', oss)
        self.assertIn(b'id = "fes.audio.pcm-s16-stereo-48k"', oss)
        self.assertNotIn(b'fes.media.blob-stream', oss)
        self.assertNotIn(b'fes.media.blob', oss)
        self.assertIn(b"required = true", oss)

    def test_oss_audio_evidence_requires_shared_pll_and_routed_pads(self) -> None:
        self.assertIsNotNone(getattr(sms_oss, "_audio_evidence", None))
        pins = {"HDMI_I2S0": "PIN_T13", "HDMI_MCLK": "PIN_U11",
                "HDMI_LRCLK": "PIN_T11", "HDMI_SCLK": "PIN_T12"}
        cells = {"system_clock.pll": {"type": "altera_pll", "parameters": {
            "reference_clock_frequency": "50.0 MHz",
            "output_clock_frequency0": "52.224 MHz",
            "output_clock_frequency1": "12.288 MHz"}}}
        ports = {}
        for index, (port, pin) in enumerate(pins.items()):
            ports[port] = {"direction": "output", "bits": [index]}
            cells[port] = {"type": "MISTRAL_OB", "connections": {"PAD": [index], "I": [index + 10]},
                           "attributes": {"LOC": pin, "IO_STANDARD": "3.3-V LVTTL", "NEXTPNR_BEL": "MISTRAL_IO.1"}}
        design = {"modules": {"top": {"ports": ports, "cells": cells}}}
        sms_oss._audio_evidence(design)
        for mutate in (
            lambda d: d["modules"]["top"]["cells"].pop("system_clock.pll"),
            lambda d: d["modules"]["top"]["cells"]["system_clock.pll"]["parameters"].update({"output_clock_frequency1": "13 MHz"}),
            lambda d: d["modules"]["top"]["cells"]["HDMI_I2S0"]["connections"].update({"I": ["0"]}),
            lambda d: d["modules"]["top"]["cells"]["HDMI_LRCLK"]["attributes"].update({"LOC": "PIN_BAD"}),
            lambda d: d["modules"]["top"]["ports"].pop("HDMI_SCLK"),
        ):
            wrong = copy.deepcopy(design)
            mutate(wrong)
            with self.assertRaises(sms_oss.BuildError):
                sms_oss._audio_evidence(wrong)

    def test_oss_audio_timing_requires_passing_12_mhz_domain(self) -> None:
        self.assertIsNotNone(getattr(sms_oss, "_audio_timing", None))
        good = {"system_clock.clocks[1]": {"constraint": 12.288, "achieved": 13.0}}
        self.assertEqual(sms_oss._audio_timing(good)[2], 13.0)
        for fmax in ({}, {"system_clock.clocks[1]": {"constraint": 12.288, "achieved": 12.287}}):
            with self.assertRaises(sms_oss.BuildError):
                sms_oss._audio_timing(fmax)

    def test_diagnostic_auth_honors_gpu_router_and_toolchain_root(self) -> None:
        with tempfile.TemporaryDirectory() as directory, ExitStack() as stack:
            output = Path(directory)
            toolchain = Path("/tmp/sms-cuda")
            (output / "synth.json").write_text("{}")
            auth = {
                name: SimpleNamespace(identity="tool", path=Path(f"/cache/install/bin/{name}"))
                for name in ("yosys", "nextpnr-mistral", "mistral")
            }
            authenticate = stack.enter_context(patch.object(
                sms_oss, "_authenticate_sms_tools", return_value=auth))
            stack.enter_context(patch.object(sms_oss, "_prepare_output", return_value=output))
            stack.enter_context(patch.object(sms_oss, "build_commands", return_value=(("yosys",), ())))
            stack.enter_context(patch.object(sms_oss, "_run_tool"))
            stack.enter_context(patch.object(
                sms_oss, "validate_synth_evidence",
                return_value={"synthesis_cells": {
                    "altera_pll": 1, "MISTRAL_IO": 2, "MISTRAL_M10K": 3, "MISTRAL_M10K_TDP": 4}}))

            def run(argv: list[str]) -> int:
                authenticate.reset_mock()
                with redirect_stdout(io.StringIO()):
                    return sms_oss.main(["--root", str(ROOT), *argv])

            cuda = ["--gpu-router", "CUDA", "--toolchain-root", str(toolchain)]
            self.assertEqual(run(["--synth-only", *cuda]), 0)
            authenticate.assert_called_once_with(
                ROOT.resolve(), cache_root=None, toolchain_root=toolchain, gpu_router="CUDA")
            self.assertEqual(run(["--synth-only"]), 0)
            authenticate.assert_called_once_with(
                ROOT.resolve(), cache_root=None, toolchain_root=None, gpu_router="HIP")
            self.assertEqual(run(["--print-commands", "--synth-only", *cuda]), 0)
            authenticate.assert_called_once_with(
                ROOT.resolve(), cache_root=None, toolchain_root=toolchain, gpu_router="CUDA")
            self.assertEqual(run(["--print-commands", "--synth-only"]), 0)
            authenticate.assert_called_once_with(
                ROOT.resolve(), cache_root=None, toolchain_root=None, gpu_router="HIP")


class SmsSyncM10kTests(unittest.TestCase):
    def test_rom_lanes_are_synchronous(self) -> None:
        rtl = (sms_oss.ROOT / "cores/fes-sms/rtl/sms_rom_link.v").read_text()
        machine = (sms_oss.ROOT / "cores/fes-sms/rtl/sms_machine.sv").read_text()
        self.assertEqual(rtl.count(".CFG_ASYNC_READ(0)"), 32)
        self.assertNotIn("CFG_ASYNC_READ(1)", rtl)
        self.assertEqual(rtl.count(".B1EN(1'b1)"), 32)
        self.assertIn(".CLK1(clk)", rtl)
        self.assertIn("bank_d <= address[14:10]", rtl)
        self.assertIn("sim_stage <= memory[address]", rtl)
        self.assertIn("assign peek_data = memory[peek_address]", rtl)
        self.assertIn(".clk(clk_sys)", machine)
        producer = (sms_oss.ROOT / "scripts/build_fes_sms_oss.py").read_text()
        self.assertIn("expected_async_read=0", producer)
        self.assertIn("reject_async_m10k_reads", producer)


def _yosys_binary() -> str | None:
    named = os.environ.get("YOSYS")
    if named and Path(named).is_file() and os.access(named, os.X_OK):
        return named
    return shutil.which("yosys")


@unittest.skipUnless(_yosys_binary(), "Yosys is required to check the SMS M10K netlist")
class SmsYosysM10kTests(unittest.TestCase):
    def test_mapped_netlist_has_no_async_m10k(self) -> None:
        yosys = _yosys_binary()
        assert yosys is not None
        sources = " ".join(sms_oss.RTL_SOURCES)
        program = (
            "read_verilog -sv -DTV80_REFRESH=1 -DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1 "
            "-I cores/fes-sms/generated "
            f"{sources}; "
            "chparam -set BUILD_ID 128'h" + "0" * 32 + " top; "
            "synth_intel_alm -nolutram -nodsp -top top -run :map_luts; "
            "autoname; select -module top; "
            "log ---SDP---; select -count t:MISTRAL_M10K; "
            "log ---TDP---; select -count t:MISTRAL_M10K_TDP; "
            "log ---ASYNC---; "
            "select -list t:MISTRAL_M10K r:CFG_ASYNC_READ=1 %i; "
            "select -list t:MISTRAL_M10K_TDP r:CFG_ASYNC_READ=1 %i; "
            "log ---LANES---; select -list t:MISTRAL_M10K r:CFG_ASYNC_READ=0 %i; "
            "log ---END---"
        )
        with tempfile.TemporaryDirectory() as directory:
            log_path = Path(directory) / "yosys.log"
            result = subprocess.run([yosys, "-l", str(log_path), "-p", program], cwd=sms_oss.ROOT,
                                    text=True, capture_output=True, check=False)
            log = log_path.read_text(encoding="utf-8", errors="replace")
        self.assertEqual(result.returncode, 0, (result.stderr or log)[-4000:])
        sections: dict[str, list[str]] = {}
        current = None
        for line in log.splitlines():
            if line.startswith("---") and line.endswith("---") and line.strip("-"):
                current = line.strip("-")
                sections[current] = []
            elif current is not None and line.strip():
                sections[current].append(line.strip())
        async_cells = [line for line in sections["ASYNC"] if line.startswith("top/")]
        lanes = sorted(line.removeprefix("top/") for line in sections["LANES"] if "machine.rom.lane" in line)
        self.assertEqual(async_cells, [])
        self.assertEqual(lanes, sorted(f"machine.rom.lane{index}" for index in range(32)))


if __name__ == "__main__":
    unittest.main()


def setUpModule():
    global ROOT, _source_fixture
    _source_fixture, ROOT = clean_module(ROOT)

def tearDownModule():
    _source_fixture.cleanup()
