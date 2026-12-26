import json
from pathlib import Path
import shutil
import subprocess
import sys
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

from scripts import build_fes_coleco_oss as coleco
from scripts.export_core_package import MAX_BUILD_RECORD_SIZE, PackageExportError, build_identity
from scripts.input_identity import input_role
from scripts.functional_execution import _gpu_machine_files, execution_environment, execution_digest
from scripts.fes_build_common import _run_tool
from scripts.search_placer_qor import route_after_synth, SearchError
from tests.producer_fixture import de10_copy_ignore


class FunctionalColecoTests(unittest.TestCase):
    def test_real_producer_closure_and_invalidation(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = Path(__file__).resolve().parents[1]
            shutil.copy2(source / "toolchain.lock", root / "toolchain.lock")
            for relative in ("scripts", "cores/fes-coleco", "cores/fes-common", "toolchains"):
                source_path = source / relative
                # The private-lock directory is absent once the last dedicated lock is deleted.
                if source_path.is_dir():
                    shutil.copytree(source_path, root / relative,
                                    ignore=shutil.ignore_patterns("__pycache__"))
            def git(*args):
                return subprocess.check_output(["git", "-C", str(root), *args], text=True).strip()
            git("init", "-q")
            git("config", "user.name", "Test")
            git("config", "user.email", "test@example.invalid")
            git("add", ".")
            git("commit", "-qm", "source")
            execution = {"gpu_device": 0, "version": 1, "environment": {"LANG": "C"}}
            def record():
                return coleco.create_build_record(root, "https://example.invalid/source", git("rev-parse", "HEAD"),
                    {"yosys": "test"}, identity_version=2, execution=execution)
            before = record()
            self.assertLessEqual(len(before), MAX_BUILD_RECORD_SIZE)
            (root / "README.md").write_text("Unrelated docs")
            git("add", "README.md")
            git("commit", "-qm", "docs")
            after = record()
            self.assertNotEqual(json.loads(before)["revision"], json.loads(after)["revision"])
            self.assertEqual(build_identity(before), build_identity(after))
            (root / "apps/ui").mkdir(parents=True)
            (root / "apps/ui/view.js").write_text("// unrelated UI change\n")
            git("add", "apps")
            git("commit", "-qm", "UI")
            self.assertEqual(build_identity(before), build_identity(record()))
            for relative in ("scripts/fes_build_common.py", "cores/fes-common/rtl/fes_application_gp.v",
                             "cores/fes-coleco/rtl/top.v", "cores/fes-coleco/clocks-oss.sdc",
                             "cores/fes-coleco/toolchain.lock"):
                with self.subTest(relative=relative):
                    path = root / relative
                    original = path.read_bytes()
                    path.write_bytes(original + b"\n")
                    after = record()
                    if input_role(relative) == 'design':
                        self.assertNotEqual(build_identity(before), build_identity(after))
                    else:
                        self.assertEqual(build_identity(before), build_identity(after))
                        self.assertNotEqual(json.loads(before)['identities']['record'], json.loads(after)['identities']['record'])
                    path.write_bytes(original)
            execution["gpu_device"] = 1
            self.assertEqual(build_identity(before), build_identity(record()))
            (root / "scripts/untracked_helper.py").write_text("unexpected")
            with self.assertRaisesRegex(PackageExportError, "untracked"):
                record()

    def test_all_producers_support_real_module_root_without_relabeling(self):
        from scripts import build_fes_pong, build_fes_zx81_oss, build_fes_sms_oss, build_fes_sg1000_oss
        producers = (build_fes_pong, build_fes_zx81_oss, coleco, build_fes_sms_oss, build_fes_sg1000_oss)
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = Path(__file__).resolve().parents[1]
            for relative in ("scripts", "cores", "boards", "toolchains"):
                source_path = source / relative
                # The private-lock directory is absent once the last dedicated lock is deleted.
                if source_path.is_dir():
                    shutil.copytree(source_path, root / relative, ignore=de10_copy_ignore(source))
            shutil.copy2(source / "toolchain.lock", root / "toolchain.lock")
            for relative in build_fes_zx81_oss.PARENT_CONFIG:
                (root / relative).parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(source.parents[1] / relative, root / relative)
            def git(*args):
                return subprocess.check_output(["git", "-C", str(root), *args], text=True).strip()
            git("init", "-q")
            git("config", "user.name", "Test")
            git("config", "user.email", "test@example.invalid")
            git("remote", "add", "origin", "https://example.invalid/fes")
            git("add", ".")
            git("commit", "-qm", "standalone")
            execution = {"gpu_device": 0, "version": 1}
            old = {producer: producer.create_build_record(root, "https://example.invalid/fes", git("rev-parse", "HEAD"),
                   {"yosys": "test"}, identity_version=2, execution=execution) for producer in producers}
            module = root / "sources/misteross"
            module.mkdir(parents=True)
            for name in ("scripts", "cores", "boards", "toolchains", "toolchain.lock"):
                path = root / name
                if path.exists():
                    path.rename(module / name)
            git("add", "-A")
            git("commit", "-qm", "import")
            (root / "unrelated-user-work").write_text("preserve")
            for producer in producers:
                with self.subTest(producer=producer.__name__):
                    repository, revision = producer._require_clean_source(module, identity_version=2)
                    self.assertEqual(repository, "https://example.invalid/fes")
                    self.assertEqual(revision, git("rev-parse", "HEAD"))
                    record = producer.create_build_record(module, repository, revision, {"yosys": "test"},
                                                         identity_version=2, execution=execution)
                    self.assertEqual(json.loads(record)["source_path"], "sources/misteross")
                    self.assertEqual(build_identity(old[producer]), build_identity(record))
                    self.assertEqual(producer._require_clean_source(module), (repository, revision))
                    if producer is build_fes_sms_oss:
                        relatives = ("scripts/fes_build_common.py", "cores/fes-common/rtl/z80/fes_z80_engine.sv",
                                     "cores/fes-sms/toolchain.lock")
                    elif producer is build_fes_sg1000_oss:
                        relatives = ("scripts/fes_build_common.py", "cores/fes-common/rtl/z80/fes_z80_engine.sv",
                                     "cores/fes-sg1000/toolchain.lock")
                    elif producer is coleco:
                        relatives = ("scripts/fes_build_common.py", "cores/fes-common/rtl/z80/fes_z80_engine.sv",
                                     "cores/fes-coleco/toolchain.lock")
                    else:
                        relatives = ("scripts/fes_build_common.py",)
                    for relative in relatives:
                        path = module / relative
                        original = path.read_bytes()
                        try:
                            path.write_bytes(original + b"\n")
                            changed = producer.create_build_record(module, repository, revision,
                                {"yosys": "test"}, identity_version=2, execution=execution)
                            if input_role(relative) == 'design':
                                self.assertNotEqual(build_identity(record), build_identity(changed))
                            else:
                                self.assertEqual(build_identity(record), build_identity(changed))
                                self.assertNotEqual(json.loads(record)['identities']['toolchain'], json.loads(changed)['identities']['toolchain'])
                        finally:
                            path.write_bytes(original)


    def test_execution_hashes_compiler_abc_and_required_support_bytes(self):
        from scripts.functional_execution import execution_inputs, _REQUIRED_YOSYS_SUPPORT
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            binary = root / "install/bin/yosys"
            binary.parent.mkdir(parents=True)
            binary.write_bytes(b"compiler one")
            binary.chmod(0o755)
            abc = binary.parent / "yosys-abc"
            abc.write_bytes(b"ABC one")
            abc.chmod(0o755)
            support = root / "install/share/yosys"
            for relative in _REQUIRED_YOSYS_SUPPORT:
                path = support / relative
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text("support")
            tools = {"yosys": binary}
            env = execution_environment(root, tools)
            with patch("scripts.functional_execution._machine_input_files", return_value=[]), \
                 patch("scripts.functional_execution.subprocess.run", return_value=SimpleNamespace(returncode=0, stdout="", stderr="")):
                before = execution_inputs(tools, env, 0)
                binary.write_bytes(b"compiler two with same version string")
                changed = execution_inputs(tools, env, 0)
                self.assertNotEqual(execution_digest(before), execution_digest(changed))
                abc.write_bytes(b"ABC two")
                self.assertNotEqual(execution_digest(changed), execution_digest(execution_inputs(tools, env, 0)))
                self.assertIn(str(abc), before["files"])
                (support / _REQUIRED_YOSYS_SUPPORT[0]).unlink()
                with self.assertRaisesRegex(ValueError, "support data"):
                    execution_inputs(tools, env, 0)
                abc.unlink()
                with self.assertRaisesRegex(ValueError, "yosys-abc"):
                    execution_inputs(tools, env, 0)

    def test_synthesis_and_route_receive_controlled_environment(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            env = execution_environment(root, {"yosys": Path(sys.executable)})
            with patch.dict("os.environ", {"YOSYS_DATDIR": "ambient", "HIP_VISIBLE_DEVICES": "99"}):
                _run_tool((sys.executable, "-c", "import os,json; print(json.dumps(dict(os.environ)))"),
                          root, root / "env.log", env=env, output_relative=Path("build/test"))
            observed = json.loads((root / "env.log").read_text())
            self.assertNotIn("YOSYS_DATDIR", observed)
            self.assertNotIn("HIP_VISIBLE_DEVICES", observed)
            with patch("scripts.search_placer_qor.subprocess.run", return_value=SimpleNamespace(returncode=1)) as run:
                with self.assertRaises(SearchError):
                    route_after_synth(nextpnr=root / "nextpnr", fixture=root / "synth.json",
                        dest=root, device="test", qsf=root / "test.qsf", sdc=None, freq=None,
                        seeds=(1,), weights=(10,), critexp=5, budget=1, mode="first-pass",
                        extra=(), gpu_devices=(2,), env=env)
                self.assertEqual(run.call_args.kwargs["env"], env)
                self.assertEqual(run.call_args.args[0][-2:], ["--gpu-device", "2"])

    def test_environment_is_explicit_and_home_is_not_ambient(self):
        tools = {"yosys": Path("/qualified/install/bin/yosys")}
        with patch.dict("os.environ", {"LD_PRELOAD": "unsafe", "YOSYS_DATDIR": "/ambient", "HOME": "/user"}):
            env = execution_environment(Path("/private/home"), tools)
        self.assertEqual(env["HOME"], "/private/home")
        self.assertEqual(env["LC_ALL"], "C")
        self.assertNotIn("LD_PRELOAD", env)
        self.assertNotIn("YOSYS_DATDIR", env)
        self.assertNotEqual(execution_digest({"gpu_device": 0}), execution_digest({"gpu_device": 1}))

    def test_execution_path_keeps_usr_local_bin_before_usr_bin(self):
        tools = {"yosys": Path("/qualified/install/bin/yosys")}
        with tempfile.TemporaryDirectory() as temporary:
            empty = Path(temporary) / "empty-bin"
            empty.mkdir()
            with patch.dict("os.environ", {"PATH": str(empty)}):
                env = execution_environment(Path("/private/home"), tools)
        path = env["PATH"].split(":")
        self.assertEqual(path[0], "/qualified/install/bin")
        self.assertIn("/usr/local/bin", path)
        self.assertLess(path.index("/usr/local/bin"), path.index("/usr/bin"))
        self.assertEqual(path[-2:], ["/usr/bin", "/bin"])
        self.assertEqual(path, list(dict.fromkeys(path)))
        self.assertTrue(env["PATH"].endswith(":/usr/bin:/bin"))

    def test_execution_path_includes_recorded_custom_ninja_directory(self):
        tools = {"yosys": Path("/qualified/install/bin/yosys")}
        with tempfile.TemporaryDirectory() as temporary:
            ninja_dir = Path(temporary) / "custom-ninja"
            ninja_dir.mkdir()
            ninja = ninja_dir / "ninja"
            ninja.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
            ninja.chmod(0o755)
            with patch.dict("os.environ", {"PATH": str(ninja_dir)}):
                env = execution_environment(Path("/private/home"), tools)
                invocation_tools = {
                    "yosys": Path("/qualified/install/bin/yosys"),
                    "ninja": ninja,
                }
                pinned = execution_environment(Path("/private/home"), invocation_tools)
            path = env["PATH"].split(":")
            self.assertIn(str(ninja_dir), path)
            self.assertEqual(shutil.which("ninja", path=env["PATH"]), str(ninja))
            self.assertEqual(pinned["PATH"].split(":").count(str(ninja_dir)), 1)
            self.assertEqual(shutil.which("ninja", path=pinned["PATH"]), str(ninja))

    def test_execution_path_deduplicates_usr_local_bin_tool_directory(self):
        tools = {
            "yosys": Path("/qualified/install/bin/yosys"),
            "ninja": Path("/usr/local/bin/ninja"),
        }
        with tempfile.TemporaryDirectory() as temporary:
            empty = Path(temporary) / "empty-bin"
            empty.mkdir()
            with patch.dict("os.environ", {"PATH": str(empty)}):
                env = execution_environment(Path("/private/home"), tools)
        path = env["PATH"].split(":")
        self.assertEqual(path.count("/usr/local/bin"), 1)
        self.assertLess(path.index("/usr/local/bin"), path.index("/usr/bin"))

    def test_execution_path_keeps_suffix_when_ninja_in_usr_bin(self):
        tools = {"yosys": Path("/qualified/install/bin/yosys")}
        with patch("scripts.functional_execution.shutil.which", return_value="/usr/bin/ninja"):
            env = execution_environment(Path("/private/home"), tools)
        path = env["PATH"].split(":")
        self.assertTrue(env["PATH"].endswith(":/usr/bin:/bin"))
        self.assertLess(path.index("/usr/local/bin"), path.index("/usr/bin"))

    def test_sealed_execution_does_not_name_the_requested_gpu(self):
        from scripts.functional_execution import execution_inputs
        with tempfile.TemporaryDirectory() as temporary:
            binary = Path(temporary) / "nextpnr-mistral"
            binary.write_bytes(b"router")
            binary.chmod(0o755)
            tools = {"nextpnr-mistral": binary}
            env = execution_environment(Path(temporary), tools)
            with patch("scripts.functional_execution._machine_input_files", return_value=[]), \
                 patch("scripts.functional_execution.subprocess.run",
                       return_value=SimpleNamespace(returncode=0, stdout="", stderr="")):
                requested_zero = execution_inputs(tools, env, 0)
                requested_one = execution_inputs(tools, env, 1)
            self.assertEqual(requested_zero["gpu_device"], "lease")
            self.assertEqual(requested_zero["gpu_selection"], "lease")
            self.assertNotIn("gpu_device_requested", requested_zero)
            self.assertEqual(requested_zero, requested_one)
            self.assertEqual(execution_digest(requested_zero), execution_digest(requested_one))
            with self.assertRaisesRegex(ValueError, "nonnegative"):
                execution_inputs(tools, env, -1)
            with self.assertRaisesRegex(ValueError, "nonnegative"):
                execution_inputs(tools, env, True)

    def test_functional_invocation_preserves_gpu_lease_routing_environment(self):
        from scripts.functional_execution import FunctionalInvocation
        lease_env = {
            "FES_GPU_IDS": "1,2",
            "GPU_RUN_DEVICE": "0",
            "GPU_RUN_EXPECTED_DEVICE": "amd:1",
            "NEXTPNR_REQUIRE_GPU": "1",
            "ROCR_VISIBLE_DEVICES": "1,2",
            "LD_PRELOAD": "ambient-loader",
            "YOSYS_DATDIR": "ambient-yosys",
        }
        tools = {"nextpnr-mistral": SimpleNamespace(
            path=Path("/qualified/install/bin/nextpnr-mistral"))}
        with patch.dict("os.environ", lease_env, clear=True), \
             patch("scripts.functional_execution.execution_inputs",
                   return_value={"environment": "captured"}) as inputs:
            invocation = FunctionalInvocation(
                tools, gpu_device=0,
                extra_env={"NEXTPNR_REQUIRE_GPU": "0", "RECIPE_VALUE": "kept"})
            self.addCleanup(invocation.close)
            self.assertEqual(invocation.env["FES_GPU_IDS"], "1,2")
            self.assertEqual(invocation.env["GPU_RUN_DEVICE"], "0")
            self.assertEqual(invocation.env["GPU_RUN_EXPECTED_DEVICE"], "amd:1")
            self.assertEqual(invocation.env["NEXTPNR_REQUIRE_GPU"], "1")
            self.assertEqual(invocation.env["ROCR_VISIBLE_DEVICES"], "1,2")
            self.assertNotIn("HIP_VISIBLE_DEVICES", invocation.env)
            self.assertNotIn("CUDA_VISIBLE_DEVICES", invocation.env)
            self.assertEqual(invocation.env["RECIPE_VALUE"], "kept")
            self.assertNotIn("LD_PRELOAD", invocation.env)
            self.assertNotIn("YOSYS_DATDIR", invocation.env)
            self.assertEqual(inputs.call_args.args[1], invocation.env)

        with patch.dict("os.environ", {"CUDA_VISIBLE_DEVICES": "ambient"}, clear=True), \
             patch("scripts.functional_execution.execution_inputs",
                   return_value={"environment": "captured"}):
            invocation = FunctionalInvocation(tools, gpu_device=0)
            self.addCleanup(invocation.close)
            self.assertNotIn("CUDA_VISIBLE_DEVICES", invocation.env)

    def test_mixed_gpu_host_records_kfd_and_nvidia(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            kfd = root / "kfd/nodes"
            (kfd / "1").mkdir(parents=True)
            (kfd / "1/properties").write_text("amd\n")
            (kfd / "1/gpu_id").write_text("1\n")
            amdgpu = root / "amdgpu-version"
            amdgpu.write_text("amdgpu 1\n")
            nvidia = root / "nvidia/gpus/0000:01:00.0"
            nvidia.mkdir(parents=True)
            (nvidia / "information").write_text("nvidia\n")
            driver = root / "nvidia-version"
            driver.write_text("driver 1\n")
            release = root / "os-release"
            release.write_text("NAME=test\n")
            recorded = _gpu_machine_files(kfd, amdgpu, root / "nvidia/gpus", driver, release)
            self.assertEqual(recorded, [
                kfd / "1/properties", kfd / "1/gpu_id", amdgpu,
                nvidia / "information", driver, release,
            ])
            nvidia_only = _gpu_machine_files(
                root / "missing-kfd", root / "missing-amdgpu",
                root / "nvidia/gpus", driver, release)
            self.assertEqual(nvidia_only, [nvidia / "information", driver, release])
            with self.assertRaisesRegex(ValueError, "KFD topology or NVIDIA"):
                _gpu_machine_files(root / "missing-kfd", amdgpu, root / "missing-nvidia", driver, release)


if __name__ == "__main__":
    unittest.main()
