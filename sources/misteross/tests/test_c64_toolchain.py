"""The C64's DE10 producer against fes's shared toolchain and GPU lane rules."""
from __future__ import annotations

import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts import build_fes_c64_oss, toolchain_cache
from scripts.build_fes_pong import BuildError
from tests import test_fes_hip_lane as hip
from tests.producer_fixture import EXECUTION, clean_module
from tests.test_build_fes_pong import publish_shared_toolchain

ROOT = Path(__file__).resolve().parents[1]


class C64ToolchainTests(unittest.TestCase):
    def test_producer_cli_defaults_functional_identity_and_rejects_v1(self):
        with patch.object(build_fes_c64_oss, "build", return_value=Path("/pkg")) as built:
            self.assertEqual(build_fes_c64_oss.main([]), 0)
            self.assertEqual(built.call_args.kwargs["identity_version"], 2)
            with self.assertRaises(SystemExit):
                build_fes_c64_oss.main(["--identity-version", "1"])
        with patch.object(build_fes_c64_oss, "synth", return_value={"synthesis_cells": {}}) as synth:
            self.assertEqual(build_fes_c64_oss.main(["--synth-only"]), 0)
            synth.assert_called_once()

    def test_toolchain_target_selects_its_lock(self) -> None:
        import subprocess
        result = subprocess.run(["make", "-n", "toolchain-fes-c64"], cwd=ROOT, text=True,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(str(ROOT / "cores/fes-c64/toolchain.lock"), result.stdout)

    def test_custom_cuda_slot_authenticates_and_changes_toolchain_identity(self) -> None:
        import importlib

        from scripts import fes_build_common
        from scripts.build_fes_c64_oss import create_build_record
        from scripts.export_core_package import build_identity

        selected = "89"
        configuration = fes_build_common.cuda_toolchain_configuration(selected)
        self.assertEqual(
            configuration,
            "gpu-router=CUDA; hip-architectures=unused; cuda-architectures=89",
        )
        with patch.dict(os.environ, {"FES_TOOLCHAIN_CUDA_ARCHITECTURES": "75;86"}, clear=False):
            multi = fes_build_common.cuda_toolchain_configuration()
        self.assertEqual(
            multi,
            "gpu-router=CUDA; hip-architectures=unused; cuda-architectures=75;86",
        )
        self.assertEqual(
            fes_build_common._cuda_architectures_from_configuration(multi),
            "75;86",
        )
        with patch.dict(os.environ, {"FES_TOOLCHAIN_CUDA_ARCHITECTURES": "native"}, clear=False):
            with self.assertRaises(BuildError):
                fes_build_common.cuda_toolchain_configuration()

        host = {"system": "Linux", "release": "test", "machine": "x86_64"}
        compiler = {"commands": {"cc": {"path": "/test/cc"}}}
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            c64 = importlib.import_module("scripts.build_fes_c64_oss")
            request, _manifest = publish_shared_toolchain(
                base, lock_path=ROOT / c64.C64_TOOLCHAIN_LOCK,
                gpu_router="CUDA", cuda_architectures=selected
            )
            with patch.dict(
                os.environ,
                {"FES_TOOLCHAIN_CUDA_ARCHITECTURES": selected, "PATH": "/bin"},
                clear=True,
            ), patch.object(toolchain_cache, "host_identity", return_value=host), patch.object(
                toolchain_cache, "compiler_inventory", return_value=compiler
            ):
                for name in hip.CudaLaneConfigurationTests.producers + ("build_fes_c64_oss",):
                    with self.subTest(producer=name):
                        producer = importlib.import_module(f"scripts.{name}")
                        self.assertEqual(
                            producer.gpu_choice("CUDA"),
                            ("cuda", "unused", configuration),
                        )
                authenticated = c64._authenticate_c64_tools(
                    ROOT, cache_root=request.cache_root, gpu_router="CUDA"
                )
            identity = authenticated["nextpnr-mistral"].identity
            self.assertIn(configuration, identity)
            self.assertEqual(authenticated["nextpnr-mistral"].path.parent.name, "bin")

        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            publish_shared_toolchain(base, lock_path=ROOT / c64.C64_TOOLCHAIN_LOCK,
                                     gpu_router="CUDA", cuda_architectures="86")
            with patch.dict(
                os.environ,
                {"FES_TOOLCHAIN_CUDA_ARCHITECTURES": selected, "PATH": "/bin"},
                clear=True,
            ), patch.object(toolchain_cache, "host_identity", return_value=host), patch.object(
                toolchain_cache, "compiler_inventory", return_value=compiler
            ):
                with self.assertRaises(BuildError):
                    c64._authenticate_c64_tools(
                        ROOT, cache_root=base / "shared-cache", gpu_router="CUDA"
                    )

        def record(tool_identity: str) -> bytes:
            # clean_module gives this test an isolated Git fixture. Keep the
            # producer's audited closure when recording its identity instead
            # of falling back to every file under scripts/ and the core roots.
            from scripts.functional_execution import AuditedRoots
            from scripts.source_closure import load_manifest

            with patch.object(
                c64,
                "source_roots_for_producer",
                return_value=AuditedRoots(load_manifest()["build_fes_c64_oss"]),
            ):
                return create_build_record(
                    ROOT,
                    "https://example.invalid/m.git",
                    "a" * 40,
                    {
                        "yosys": "commit=y; sha256=" + "b" * 64,
                        "mistral": "commit=m; sha256=" + "c" * 64,
                        "nextpnr-mistral": tool_identity,
                    },
                    execution=EXECUTION,
                    gpu_backend="cuda",
                    gpu_architectures="unused",
                )

        default_identity = "commit=n; sha256=" + "d" * 64 + "; " + fes_build_common.FES_CUDA_TOOLCHAIN_CONFIGURATION
        custom_identity = "commit=n; sha256=" + "d" * 64 + "; " + configuration
        default_bytes = record(default_identity)
        custom_bytes = record(custom_identity)
        custom_record = json.loads(custom_bytes)
        self.assertIn(configuration, custom_record["tools"]["nextpnr-mistral"])
        self.assertEqual(build_identity(default_bytes), build_identity(custom_bytes))
        self.assertNotEqual(json.loads(default_bytes)['identities']['toolchain'], json.loads(custom_bytes)['identities']['toolchain'])
        self.assertNotEqual(json.loads(default_bytes)["tools"], custom_record["tools"])


def setUpModule():
    global ROOT, _source_fixture
    _source_fixture, ROOT = clean_module(ROOT)


def tearDownModule():
    _source_fixture.cleanup()


if __name__ == "__main__":
    unittest.main()
