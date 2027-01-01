import unittest
import time
from unittest import mock

from scripts import quartus_jobs as jobs


class ToolchainPickTests(unittest.TestCase):
    def setUp(self):
        for patch in (mock.patch.object(jobs, "place_dispatch_claim", return_value=None),
                      mock.patch.object(jobs, "release_dispatch_claim")):
            patch.start()
            self.addCleanup(patch.stop)

    def test_auto_wakes_burst_and_checks_toolchain(self):
        host = "fes-gcp-burst"
        commit = "a" * 40
        for toolchain_ready in (True, False):
            with self.subTest(toolchain_ready=toolchain_ready), \
                 mock.patch.object(jobs, "pick", return_value=(None, [{"host": host, "error": "stopped"}], False)), \
                 mock.patch.object(jobs, "active_burst_hosts", return_value=[host]), \
                 mock.patch.object(jobs, "_wake_burst_host", return_value=True) as wake, \
                 mock.patch.object(jobs, "probe", return_value={"host": host, "home": "/fake", "free": 1,
                                    "available_kib": 100 * 1024 ** 2, "reserved_kib": 0}), \
                 mock.patch.object(jobs, "is_ready", return_value=True), \
                 mock.patch.object(jobs, "_workload_for", return_value={"reserved_peak_gib": 1}), \
                 mock.patch.object(jobs, "host_has_pc386_toolchain", return_value=(toolchain_ready, "missing")) as check:
                result = jobs._select_host("lite", "auto", time.monotonic() + 60, "test", ["true"],
                                           commit, allow_burst=True, needs_toolchain="pc386")
            wake.assert_called_once()
            check.assert_called_once()
            self.assertEqual(result[0] if toolchain_ready else result, host if toolchain_ready else 75)

    def test_skips_unready_host(self):
        def probe(host, edition, timeout=60):
            return {"host": host, "free": 1, "available_kib": 100 * 1024 ** 2,
                    "reserved_kib": 0, "home": "/fake"}
        with mock.patch.object(jobs, "probe", side_effect=probe), \
             mock.patch.object(jobs, "host_has_pc386_toolchain", side_effect=lambda host, *a, **k:
                               (host == "chip-30x0-ai-dev", "missing")):
            host, _, ready = jobs.pick("lite", allow_burst=False, needs_toolchain="pc386")
        self.assertEqual((host, ready), ("chip-30x0-ai-dev", True))

    def test_probes_say_how_many_jobs_fit(self):
        gib = 1024 ** 2
        hosts = {"powerboat": dict(free=3, available_kib=100 * gib, committed_kib=10 * gib, pool_cap_kib=35 * gib),
                 "chip-30x0-ai-dev": dict(free=2, available_kib=17 * gib),
                 "fes-hetzner": dict(free=4, available_kib=100 * gib)}
        with mock.patch.object(jobs, "probe", side_effect=lambda host, *a, **k: dict(hosts[host], host=host)), \
             mock.patch.object(jobs, "_workload_for", return_value={"reserved_peak_gib": 9}), \
             mock.patch.object(jobs, "burst_has_de25_vendor",
                               side_effect=lambda host, timeout: (host != "fes-hetzner", "another zip")), \
             mock.patch.object(jobs, "_VENDOR_BLOCK", {}):
            _, probes, ready = jobs.pick("pro", needs_vendor="de25")
        self.assertTrue(ready)
        self.assertEqual({p["host"]: p.get("fits", 0) for p in probes},
                         {"powerboat": 2, "chip-30x0-ai-dev": 1, "fes-hetzner": 0})

    def test_auto_retries_after_capability_refusal(self):
        def select(edition, asked, deadline, label, command, commit, **kwargs):
            host = "chip-30x0-ai-dev" if "powerboat" in kwargs["exclude"] else "powerboat"
            return host, [{"host": host, "home": "/fake", "workload": {"reserved_peak_gib": 1}}]
        def process(code):
            child = mock.Mock()
            child.poll.return_value = code
            child.returncode = code
            return child
        with mock.patch.object(jobs, "_select_host", side_effect=select), \
             mock.patch.object(jobs, "resolve_pushed", return_value="a" * 40), \
             mock.patch.object(jobs.subprocess, "check_output", return_value="https://example.invalid/repo"), \
             mock.patch.object(jobs, "remote_script", return_value=("script", "/fake/run")), \
             mock.patch.object(jobs, "local_host", return_value="none"), \
             mock.patch.object(jobs, "remote_capability_refusal", return_value=True) as refusal, \
             mock.patch.object(jobs, "notify"), \
             mock.patch.object(jobs, "_dispatch", side_effect=[process(75), process(0)]) as dispatch:
            self.assertEqual(jobs.remote("lite", "auto", "HEAD", "", ["true"],
                                         needs_toolchain="pc386"), 0)
        self.assertEqual(dispatch.call_count, 2)
        refusal.assert_called_once_with("powerboat", "/fake/run")

    def _retry_count(self, codes, capability):
        def select(edition, asked, deadline, label, command, commit, **kwargs):
            host = "chip-30x0-ai-dev" if "powerboat" in kwargs["exclude"] else "powerboat"
            return host, [{"host": host, "home": "/fake", "workload": {"reserved_peak_gib": 1}}]

        def process(code):
            child = mock.Mock()
            child.poll.return_value = code
            child.returncode = code
            return child
        with mock.patch.object(jobs, "_select_host", side_effect=select), \
             mock.patch.object(jobs, "resolve_pushed", return_value="a" * 40), \
             mock.patch.object(jobs.subprocess, "check_output", return_value="https://example.invalid/repo"), \
             mock.patch.object(jobs, "remote_script", return_value=("script", "/fake/run")), \
             mock.patch.object(jobs, "local_host", return_value="none"), \
             mock.patch.object(jobs, "remote_capability_refusal", return_value=capability), \
             mock.patch.object(jobs, "notify"), \
             mock.patch.object(jobs, "_dispatch", side_effect=[process(c) for c in codes]) as dispatch:
            code = jobs.remote("lite", "auto", "HEAD", "", ["true"], needs_toolchain="pc386")
        return code, dispatch.call_count

    def test_other_exit_75_refusals_are_not_retried(self):
        # e.g. low disk space or a missing vendor archive: exit 75, but no capability marker.
        self.assertEqual(self._retry_count([75, 0], capability=False), (75, 1))

    def test_named_host_is_not_retried(self):
        child = mock.Mock()
        child.poll.return_value = 75
        child.returncode = 75
        with mock.patch.object(jobs, "_select_host",
                               return_value=("powerboat", [{"host": "powerboat", "home": "/fake",
                                                            "workload": {"reserved_peak_gib": 1}}])), \
             mock.patch.object(jobs, "resolve_pushed", return_value="a" * 40), \
             mock.patch.object(jobs.subprocess, "check_output", return_value="https://example.invalid/repo"), \
             mock.patch.object(jobs, "remote_script", return_value=("script", "/fake/run")), \
             mock.patch.object(jobs, "local_host", return_value="none"), \
             mock.patch.object(jobs, "remote_capability_refusal", return_value=True) as refusal, \
             mock.patch.object(jobs, "notify"), \
             mock.patch.object(jobs, "_dispatch", return_value=child) as dispatch:
            self.assertEqual(jobs.remote("lite", "powerboat", "HEAD", "", ["true"],
                                         needs_toolchain="pc386"), 75)
        self.assertEqual(dispatch.call_count, 1)
        refusal.assert_not_called()

    def test_capability_refusal_marker(self):
        import subprocess as sp
        cases = {
            "no ready pc386-lock Yosys slot on chip-30x0-ai-dev\n": True,
            "quartus_jobs: refusing: /data/projects has 12G free, under 30G\n": False,
            "missing DE25 vendor archive on chip-30x0-ai-dev\n": False,
            "": False,
        }
        for text, expected in cases.items():
            with mock.patch.object(jobs, "local_host", return_value="powerboat"), \
                 mock.patch.object(jobs.subprocess, "run",
                                   return_value=sp.CompletedProcess([], 0, text, "")):
                self.assertEqual(jobs.remote_capability_refusal("powerboat", "/fake/run"), expected, text)

    def test_host_has_pc386_toolchain_checks_selected_variant_only(self):
        import base64
        import subprocess as sp
        import sys
        fake_cache = (
            "READY = {'OFF'}\n"
            "def request_from_environment(root, lock, cache_root, gpu_router):\n"
            "    return gpu_router\n"
            "def verify_ready(req):\n"
            "    if req not in READY:\n"
            "        raise RuntimeError(f'missing {req}')\n"
        )
        encoded = base64.b64encode(fake_cache.encode("ascii")).decode("ascii")
        cases = [
            # (gpu_router env, has_hipcc, has_nvcc, want_ok, want_err_substr)
            ("", False, True, False, "CUDA: missing CUDA"),
            ("", True, False, False, "HIP: missing HIP"),
            ("", False, False, True, ""),
            ("OFF", False, True, True, ""),
            ("CUDA", False, False, False, "CUDA: missing CUDA"),
        ]
        captured = {}

        def fake_check_output(cmd, **kwargs):
            return b""

        def fake_run(cmd, input="", **kwargs):
            captured["program"] = input
            return sp.CompletedProcess(cmd, 0, "", "")

        for gpu_router, has_hipcc, has_nvcc, want_ok, want_err in cases:
            with self.subTest(gpu_router=gpu_router, has_hipcc=has_hipcc, has_nvcc=has_nvcc), \
                 mock.patch.object(jobs, "local_host", return_value="chip-30x0-ai-dev"), \
                 mock.patch.dict(jobs.os.environ, {"FES_GPU_ROUTER": gpu_router}, clear=False), \
                 mock.patch.object(jobs.subprocess, "check_output", side_effect=fake_check_output), \
                 mock.patch.object(jobs.subprocess, "run", side_effect=fake_run):
                jobs.host_has_pc386_toolchain("chip-30x0-ai-dev", "a" * 40)
            # Execute the generated probe script with a stubbed toolchain_cache and compiler lookup.
            script = captured["program"].replace(
                base64.b64encode((jobs.ROOT / "scripts/toolchain_cache.py").read_bytes()).decode("ascii"),
                encoded,
            )
            harness = (
                "import pathlib, shutil\n"
                f"shutil.which = lambda name, path=None: '/usr/bin/' + name if name in "
                f"{ {'hipcc'} if has_hipcc else ({'nvcc'} if has_nvcc else set()) !r} else None\n"
                "pathlib.Path.is_file = lambda self: False\n"
                + script
            )
            result = sp.run([sys.executable, "-c", harness], text=True, capture_output=True)
            self.assertEqual(result.returncode == 0, want_ok, f"stdout={result.stdout!r} stderr={result.stderr!r}")
            if want_err:
                self.assertIn(want_err, result.stderr)

    def test_remote_script_forwards_gpu_router_override(self):
        kwargs = dict(
            commit="a" * 40, host="chip-30x0-ai-dev", home="/home/deano",
            edition="lite", label="pc386", origin="https://example.invalid/repo",
            stamp="20270101T173000Z", command=["true"],
        )
        with mock.patch.dict(jobs.os.environ, {"FES_GPU_ROUTER": "OFF"}, clear=False):
            script, _ = jobs.remote_script(**kwargs)
        self.assertIn("export FES_GPU_ROUTER=OFF", script)
        with mock.patch.dict(jobs.os.environ, {"FES_GPU_ROUTER": ""}, clear=False):
            script, _ = jobs.remote_script(**kwargs)
        self.assertNotIn("export FES_GPU_ROUTER=", script)
