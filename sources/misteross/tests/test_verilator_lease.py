"""The Verilator lease and the verilator_jobs.py queue."""
from __future__ import annotations

import contextlib
import io
import json
import os
from pathlib import Path
import shlex
import signal
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import verilator_jobs as jobs  # noqa: E402
from scripts import verilator_tools as vt  # noqa: E402


def child(code: str, pools) -> subprocess.CompletedProcess:
    prelude = (f"import sys; sys.path.insert(0, {str(MISTEROSS)!r})\n"
               "from scripts import verilator_tools as vt\n"
               f"vt.LEASE_POOLS = { {'powerboat': tuple(pools)} !r}\n"
               "vt.DEFAULT_POOL = tuple(%r)\n" % (tuple(pools),))
    # DEFAULT_POOL assignment above is messy; set both pools to the test files.
    prelude = (f"import sys; sys.path.insert(0, {str(MISTEROSS)!r})\n"
               "from scripts import verilator_tools as vt\n"
               f"vt.LEASE_POOLS = {{}}\n"
               f"vt.DEFAULT_POOL = {tuple(pools)!r}\n")
    return subprocess.run([sys.executable, "-c", prelude + code],
                          capture_output=True, text=True, timeout=30)


class LeaseTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        root = Path(self.directory.name)
        self.pools = (str(root / "slot-1.lock"), str(root / "slot-2.lock"))
        patches = [
            mock.patch.object(vt, "LEASE_POOLS", {}),
            mock.patch.object(vt, "DEFAULT_POOL", self.pools),
            mock.patch.dict(vt._process_held, clear=True),
            mock.patch.dict(os.environ, {vt.LEASE_ENV: "1"}, clear=False),
        ]
        for patch in patches:
            patch.start()
            self.addCleanup(patch.stop)

    def unrelated(self, code: str) -> Path:
        output = Path(self.directory.name) / f"unrelated-{time.monotonic_ns()}.out"
        prelude = (f"import sys; sys.path.insert(0, {str(MISTEROSS)!r})\n"
                   "from scripts import verilator_tools as vt\n"
                   f"vt.LEASE_POOLS = {{}}\n"
                   f"vt.DEFAULT_POOL = {self.pools!r}\n")
        script = Path(self.directory.name) / f"{output.stem}.py"
        script.write_text(prelude + textwrap.dedent(code))
        subprocess.run(["setsid", "-f", "sh", "-c", f"exec {shlex.quote(sys.executable)} "
                        f"{shlex.quote(str(script))} > {shlex.quote(str(output))} 2>&1"], check=True)
        return output

    def wait_for(self, output: Path, text: str, seconds: float = 20) -> str:
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if output.is_file() and text in output.read_text():
                return output.read_text()
            time.sleep(0.05)
        self.fail(f"{text!r} not in {output.read_text() if output.is_file() else 'no output'}")

    def test_slots_are_taken_in_order_reentrantly_and_released(self):
        with vt.verilator_lease() as first:
            self.assertEqual(first, self.pools[0])
            with vt.verilator_lease() as again:
                self.assertEqual(again, first)
            other = self.unrelated("with vt.verilator_lease() as path: print('took', path, flush=True)\n")
            self.assertIn(f"took {self.pools[1]}", self.wait_for(other, "took"))
            self.assertEqual(vt.held_verilator_lease(), first)
        self.assertIsNone(vt.held_verilator_lease())
        self.assertEqual(vt.flock_holders(self.pools[0]), set())

    def test_a_full_pool_waits_and_slot_files_are_never_replaced(self):
        held = []
        with vt.verilator_lease() as first:
            held.append(first)
            with vt.verilator_lease():
                pass
        # Fill both slots from unrelated processes.
        a = self.unrelated("with vt.verilator_lease():\n    print('held-a', flush=True)\n    import time; time.sleep(8)\n")
        self.wait_for(a, "held-a")
        b = self.unrelated("with vt.verilator_lease():\n    print('held-b', flush=True)\n    import time; time.sleep(8)\n")
        self.wait_for(b, "held-b")
        inode = os.stat(self.pools[0]).st_ino
        waiter = self.unrelated("print('waiting', flush=True)\n"
                                "with vt.verilator_lease(): print('took', flush=True)\n")
        self.wait_for(waiter, "waiting")
        time.sleep(2)
        self.assertNotIn("took", waiter.read_text())
        self.assertEqual(os.stat(self.pools[0]).st_ino, inode)

    def test_a_child_of_a_leasing_process_holds_the_lease(self):
        with vt.verilator_lease() as path:
            result = child("print(vt.held_verilator_lease())", self.pools)
        self.assertEqual(result.stdout.strip(), path, result.stderr)

    def test_nested_lease_does_not_deadlock(self):
        with vt.verilator_lease() as path:
            nested = child(
                "with vt.verilator_lease() as inner:\n"
                "    print(inner)\n",
                self.pools)
        self.assertEqual(nested.stdout.strip(), path, nested.stderr)

    def test_version_probe_is_not_a_leased_launch(self):
        self.assertFalse(vt.leased_launch(["verilator", "--version"]))
        self.assertFalse(vt.leased_launch(["verilator", "-Wno-PROCASSINIT", "--version"]))
        self.assertTrue(vt.leased_launch(["verilator", "--cc", "--build", "top.v"]))
        self.assertTrue(vt.leased_launch(["build/sim/pong/Vpong_game"]))

    def test_unlisted_host_does_not_require_a_lease(self):
        with mock.patch.object(vt, "LEASE_POOLS", vt._BUILTIN_LEASE_POOLS), \
                mock.patch.object(vt, "canonical_host", return_value="laptop"), \
                mock.patch.dict(os.environ, {vt.LEASE_ENV: ""}, clear=False):
            self.assertFalse(vt.lease_required())
            with vt.verilator_lease() as slot:
                self.assertEqual(slot, "unleased")

    def test_chip_hostname_aliases_share_the_listed_pool_and_budget(self):
        with mock.patch.object(vt, "LEASE_POOLS", vt._BUILTIN_LEASE_POOLS), \
                mock.patch.dict(os.environ, {vt.LEASE_ENV: ""}, clear=False):
            for name in ("chip-30x0-ai-dev", "fes-build-3090", "chip-30x0-ai-dev.local",
                         "fes-build-3090.lan"):
                self.assertEqual(vt.canonical_host(name), "chip-30x0-ai-dev", name)
                self.assertTrue(vt.lease_required(name), name)
                self.assertEqual(vt.host_budget(name), (23, 8), name)
                self.assertEqual(len(vt.lease_pool(name)), 2, name)
            with mock.patch.object(vt.socket, "gethostname", return_value="chip-30x0-ai-dev"):
                self.assertEqual(vt.canonical_host(), "chip-30x0-ai-dev")
                self.assertTrue(vt.lease_required())
                self.assertEqual(vt.host_budget(), (23, 8))
            with mock.patch.object(vt.socket, "gethostname", return_value="fes-build-3090"):
                self.assertEqual(vt.canonical_host(), "chip-30x0-ai-dev")
                self.assertTrue(vt.lease_required())
                self.assertEqual(vt.host_budget(), (23, 8))


class JobsTests(unittest.TestCase):
    def setUp(self):
        hosts = mock.patch.object(jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev", "fes-hetzner"))
        hosts.start()
        self.addCleanup(hosts.stop)
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        root = Path(self.directory.name)
        self.pools = (str(root / "slot-1.lock"), str(root / "slot-2.lock"))
        plenty = os.statvfs("/")  # placeholder to keep import use obvious
        del plenty
        disk = mock.Mock(free=500 * 1024 ** 3)
        for patch in (
            mock.patch.object(vt, "LEASE_POOLS", {}),
            mock.patch.object(vt, "DEFAULT_POOL", self.pools),
            mock.patch.dict(vt._process_held, clear=True),
            mock.patch.dict(os.environ, {vt.LEASE_ENV: "1"}, clear=False),
            mock.patch.object(jobs, "active_burst_hosts", return_value=()),
            mock.patch.object(jobs.shutil, "disk_usage", return_value=disk),
            mock.patch.object(jobs, "_mem_available_kib", return_value=500 * 1024 ** 2),
            mock.patch.object(jobs, "_load_1m", return_value=0.1),
            mock.patch.object(jobs, "ADMISSION_LOCK", str(root / "admission.lock")),
            mock.patch.object(jobs, "ADMISSION_WAITERS", str(root / "waiting")),
            mock.patch.object(jobs, "DISPATCH_CLAIMS", str(root / "claims")),
            mock.patch.object(jobs, "place_dispatch_claim", return_value=None),
            mock.patch.object(jobs, "release_dispatch_claim"),
            mock.patch.object(vt, "host_budget", return_value=(62, 0)),
            mock.patch.object(vt, "peak_rss_gib", return_value=1),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def _ready(self, host, **extra):
        gib = 1024 ** 2
        row = {"host": host, "free": 2, "available_kib": 40 * gib, "reserved_kib": 0,
               "home": "/h", "slots": {"a": False, "b": False}, "free_disk_gib": 100,
               "verilator": "/usr/bin/verilator", "load_1m": 1.0, "cpus": 16,
               "held_quartus_slots": 0, "holders": {}}
        row.update(extra)
        return row

    def test_process_exiting_between_stat_and_statm_keeps_descendants_in_the_lease(self):
        proc = Path(self.directory.name)
        for pid, parent in ((101, 1), (102, 101), (103, 102), (104, 1)):
            entry = proc / str(pid)
            entry.mkdir()
            (entry / "stat").write_text(f"{pid} (test) S {parent} 0")
            if pid != 102:
                (entry / "statm").write_text("12 3")
                (entry / "environ").write_bytes(b"")

        with mock.patch.object(jobs.os, "getpid", return_value=100), \
                mock.patch.object(jobs.os, "listdir", return_value=os.listdir(proc)), \
                mock.patch.object(jobs, "Path", side_effect=lambda p: proc / Path(p).relative_to("/proc")):
            live = jobs.job_processes("test", root=101)
        resident = 3 * (os.sysconf("SC_PAGE_SIZE") // 1024)
        self.assertEqual(live, {101: resident, 102: 0, 103: resident})

    def test_run_holds_the_lease_for_the_job(self):
        run_dir = Path(self.directory.name) / "run"
        run_dir.mkdir()
        code = ("import sys; sys.path.insert(0, %r)\n"
                "from scripts import verilator_tools as vt\n"
                "vt.LEASE_POOLS = {}; vt.DEFAULT_POOL = %r\n"
                "import os; os.environ['FES_VERILATOR_LEASE'] = '1'\n"
                "raise SystemExit(0 if vt.held_verilator_lease() else 3)\n") % (str(MISTEROSS), self.pools)
        with mock.patch.dict(os.environ, {"FES_VERILATOR_RUN_DIR": str(run_dir)}):
            self.assertEqual(jobs.run("test", [sys.executable, "-c", code], sample_seconds=0.2,
                                      stay=True), 0)
        receipt = json.loads((run_dir / "result.json").read_text())
        self.assertEqual(receipt["status"], "finished")
        self.assertIsNone(vt.held_verilator_lease())

    def test_timeout_kills_orphaned_job_processes(self):
        marker = Path(self.directory.name) / "orphan.pid"
        script = Path(self.directory.name) / "orphan.py"
        script.write_text(
            "import os, time, pathlib\n"
            f"pathlib.Path({str(marker)!r}).write_text(str(os.getpid()))\n"
            "time.sleep(60)\n")
        launcher = Path(self.directory.name) / "launch.py"
        launcher.write_text(
            "import subprocess, sys, time\n"
            f"subprocess.Popen([sys.executable, {str(script)!r}])\n"
            "time.sleep(60)\n")
        code = jobs.run("cap", [sys.executable, str(launcher)], sample_seconds=0.2,
                        cap_seconds=1.5, stay=True)
        self.assertEqual(code, 124)
        deadline = time.monotonic() + 5
        pid = None
        while time.monotonic() < deadline and marker.is_file():
            pid = int(marker.read_text())
            try:
                os.kill(pid, 0)
            except OSError:
                pid = None
                break
            time.sleep(0.1)
        self.assertIsNone(pid, "orphaned simulation process survived the time cap")

    def test_pick_skips_a_host_without_verilator(self):
        probes = {
            "powerboat": self._ready("powerboat"),
            "chip-30x0-ai-dev": self._ready("chip-30x0-ai-dev"),
            "fes-hetzner": self._ready("fes-hetzner", verilator="", free=8,
                                       available_kib=100 * 1024 ** 2, cpus=32),
        }
        with mock.patch.object(jobs, "probe", lambda host, timeout=60: probes[host]):
            host, _, ready = jobs.pick()
        self.assertTrue(ready)
        self.assertNotEqual(host, "fes-hetzner")
        self.assertIn(host, ("powerboat", "chip-30x0-ai-dev"))

    def test_pick_prefers_fes_hetzner_when_it_has_verilator_and_capacity(self):
        probes = {
            "powerboat": self._ready("powerboat", free=3, available_kib=40 * 1024 ** 2, cpus=24),
            "chip-30x0-ai-dev": self._ready("chip-30x0-ai-dev", free=1, cpus=16),
            "fes-hetzner": self._ready("fes-hetzner", free=4, available_kib=100 * 1024 ** 2, cpus=32),
        }
        with mock.patch.object(jobs, "probe", lambda host, timeout=60: probes[host]):
            host, _, ready = jobs.pick()
        self.assertEqual((host, ready), ("fes-hetzner", True))

        probes["fes-hetzner"]["free"] = 0
        with mock.patch.object(jobs, "probe", lambda host, timeout=60: probes[host]):
            host, _, ready = jobs.pick()
        self.assertEqual((host, ready), ("powerboat", True))

    def test_pick_ranks_by_load_memory_and_quartus_pressure(self):
        probes = {
            "powerboat": self._ready("powerboat", free=2, load_1m=20.0, held_quartus_slots=2,
                                     available_kib=16 * 1024 ** 2, cpus=24),
            "chip-30x0-ai-dev": self._ready("chip-30x0-ai-dev", free=2, load_1m=1.0,
                                            held_quartus_slots=0, available_kib=18 * 1024 ** 2),
            "fes-hetzner": self._ready("fes-hetzner", verilator="", free=8, cpus=32),
        }
        with mock.patch.object(jobs, "probe", lambda host, timeout=60: probes[host]):
            host, _, ready = jobs.pick()
        self.assertEqual((host, ready), ("chip-30x0-ai-dev", True))

    def test_pick_never_chooses_burst_unless_asked(self):
        probes = {
            "powerboat": self._ready("powerboat", free=0),
            "chip-30x0-ai-dev": self._ready("chip-30x0-ai-dev", free=0),
            "fes-hetzner": self._ready("fes-hetzner", free=0),
            "fes-gcp-burst": self._ready("fes-gcp-burst", free=2),
        }
        probed = []

        def probe(host, timeout=60):
            probed.append(host)
            return dict(probes[host])

        with mock.patch.object(jobs, "probe", side_effect=probe), \
                mock.patch.object(jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, ready = jobs.pick()
            self.assertFalse(ready)
            self.assertNotIn("fes-gcp-burst", probed)
            host, _, ready = jobs.pick(allow_burst=True)
        self.assertEqual((host, ready), ("fes-gcp-burst", True))

    def test_a_direct_run_yields_when_another_host_is_ready(self):
        marker = Path(self.directory.name) / "yield-started"
        run_dir = Path(self.directory.name) / "yield-run"
        run_dir.mkdir()
        with mock.patch.object(jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(jobs, "other_ready_local_host", return_value="fes-hetzner"), \
                mock.patch.dict(os.environ, {"FES_VERILATOR_RUN_DIR": str(run_dir)}), \
                mock.patch("sys.stderr", new_callable=io.StringIO) as err:
            code = jobs.run("", [sys.executable, "-c", f"open({str(marker)!r}, 'w').close()"],
                            sample_seconds=0.1, cap_seconds=5, yield_after_seconds=0.1)
        self.assertEqual(code, jobs.OTHER_HOST_EXIT)
        self.assertFalse(marker.exists())
        self.assertEqual(vt.flock_holders(self.pools[0]), set())
        result = json.loads((run_dir / "result.json").read_text())
        self.assertEqual(result["status"], "other-host-ready")
        self.assertEqual(result["exit"], 76)
        self.assertIn("fes-hetzner is ready", err.getvalue())

    def test_a_direct_run_yields_when_waiting_for_a_slot(self):
        # flock is per-process, so the holders must be other processes.
        held = []
        for index, path in enumerate(self.pools):
            output = Path(self.directory.name) / f"slot-holder-{index}.out"
            prelude = (f"import sys, time; sys.path.insert(0, {str(MISTEROSS)!r})\n"
                       "from scripts import verilator_tools as vt\n"
                       "vt.LEASE_POOLS = {}\n"
                       f"vt.DEFAULT_POOL = {self.pools!r}\n")
            script = Path(self.directory.name) / f"slot-holder-{index}.py"
            script.write_text(prelude + "with vt.verilator_lease():\n"
                              "    print('held', flush=True)\n"
                              "    time.sleep(12)\n")
            subprocess.run(["setsid", "-f", "sh", "-c",
                            f"exec {shlex.quote(sys.executable)} {shlex.quote(str(script))} "
                            f"> {shlex.quote(str(output))} 2>&1"], check=True)
            held.append(output)
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline and not all(
                path.is_file() and "held" in path.read_text() for path in held):
            time.sleep(0.05)
        self.assertTrue(all(path.is_file() and "held" in path.read_text() for path in held))
        marker = Path(self.directory.name) / "slot-yield"
        with mock.patch.object(jobs, "other_ready_local_host", return_value="chip-30x0-ai-dev"), \
                mock.patch.object(jobs, "ADMISSION_RETRY_SECONDS", 0.05):
            code = jobs.run("", ["touch", str(marker)], sample_seconds=0.1,
                            cap_seconds=8, yield_after_seconds=0.1)
        self.assertEqual(code, jobs.OTHER_HOST_EXIT)
        self.assertFalse(marker.exists())

    def test_stay_keeps_waiting_instead_of_yielding(self):
        marker = Path(self.directory.name) / "stay-started"
        memory = {"kib": 1}

        def available():
            if memory["kib"] == 1:
                memory["kib"] = 500 * 1024 ** 2
                return 1
            return memory["kib"]

        with mock.patch.object(jobs, "_mem_available_kib", side_effect=available), \
                mock.patch.object(jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(jobs, "other_ready_local_host", return_value="fes-hetzner") as other:
            code = jobs.run("", ["touch", str(marker)], sample_seconds=0.1,
                            cap_seconds=5, stay=True, yield_after_seconds=0.05)
        self.assertEqual(code, 0)
        self.assertTrue(marker.exists())
        other.assert_not_called()

    def test_yield_never_picks_or_wakes_burst(self):
        probed = []

        def probe(host, timeout=60):
            probed.append(host)
            ready = host == "fes-gcp-burst"
            return self._ready(host, free=1 if ready else 0)

        with mock.patch.object(jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(jobs, "probe", side_effect=probe), \
                mock.patch.object(jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            other = jobs.other_ready_local_host(timeout=1)
        self.assertIsNone(other)
        self.assertNotIn("fes-gcp-burst", probed)

    def test_dispatch_claim_counts_as_a_used_slot_and_expires(self):
        claims = Path(jobs.DISPATCH_CLAIMS)
        claims.mkdir()
        live = claims / "aaaaaaaaaaaaaaaa.json"
        live.write_text(json.dumps({"peak_gib": 4, "expires": time.time() + 60}))
        stale = claims / "bbbbbbbbbbbbbbbb.json"
        stale.write_text(json.dumps({"peak_gib": 4, "expires": time.time() - 5}))
        # Run the probe program against this host's temp claim directory.
        config = json.dumps({"slots": list(self.pools), "waiters": jobs.ADMISSION_WAITERS,
                             "projects": self.directory.name, "claims": str(claims)})
        result = subprocess.run([sys.executable, "-c", jobs.PROBE, config],
                                capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        self.assertEqual(data["claimed_slots"], 1)
        self.assertFalse(stale.exists())

    def test_run_clears_its_dispatch_claim_once_it_holds_the_slot(self):
        claims = Path(jobs.DISPATCH_CLAIMS)
        claims.mkdir()
        claim_id = "cccccccccccccccc"
        path = claims / f"{claim_id}.json"
        path.write_text(json.dumps({"peak_gib": 1, "expires": time.time() + 60}))
        with mock.patch.dict(os.environ, {jobs.DISPATCH_CLAIM_ENV: claim_id}):
            self.assertEqual(jobs.run("claim", ["true"], sample_seconds=0.1, stay=True), 0)
        self.assertFalse(path.exists())

    def test_remote_script_runs_under_verilator_jobs_run(self):
        script, run_dir = jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", label="sim",
            command=["make", "sim-fes-pong"], stamp="20261227T000000Z",
            origin="https://github.com/fes-system/fes.git")
        self.assertIn("/data/projects/fes-verilator/runs/", run_dir)
        self.assertIn("verilator_jobs.py run --label", script)
        self.assertIn("make sim-fes-pong", script)
        self.assertNotIn("--stay", script)

    def test_remote_script_writes_owner_before_the_worktree(self):
        script, run_dir = jobs.remote_script(
            commit="b" * 40, host="fes-hetzner", home="/home/u", label="pong",
            command=["make", "sim-fes-pong"], stamp="20261227T000000Z",
            origin="https://github.com/fes-system/fes.git")
        owner_at = script.index("/OWNER")
        worktree_at = script.index("worktree add")
        self.assertLess(owner_at, worktree_at)
        self.assertIn("owner: verilator_jobs.py / FES", script)
        self.assertIn("purpose: remote Verilator job pong for " + "b" * 40 + " on fes-hetzner", script)
        self.assertIn("created:", script)
        self.assertIn("expires:", script)
        record = jobs.owner_record(host="fes-hetzner", commit="b" * 40, label="pong",
                                   created="2026-12-27", expires="2026-12-29")
        self.assertIn("owner: verilator_jobs.py / FES", record)
        self.assertIn("expires: 2026-12-29", record)
        written = Path(self.directory.name) / "run"
        written.mkdir()
        snippet = (
            "set -euo pipefail\n"
            f"cat > {shlex.quote(str(written / 'OWNER'))} <<'OWNER_EOF'\n"
            f"{record}OWNER_EOF\n"
        )
        result = subprocess.run(["bash", "-c", snippet], capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        text = (written / "OWNER").read_text()
        self.assertIn("owner: verilator_jobs.py / FES", text)
        self.assertIn("purpose:", text)
        self.assertIn("expires: 2026-12-29", text)
        self.assertTrue(run_dir.startswith("/data/projects/fes-verilator/runs/"))

    def test_remote_job_sees_verilator_installed_off_path(self):
        bindir = Path(self.directory.name) / "fes-verilator" / "bin"
        bindir.mkdir(parents=True)
        fake = bindir / "verilator"
        fake.write_text("#!/bin/sh\necho fake-verilator\n")
        fake.chmod(0o755)
        share = bindir.parent / "share" / "verilator"
        share.mkdir(parents=True)
        # Drive the same PATH export the remote script uses, against this fake install.
        setup = "\n".join([
            "set -euo pipefail",
            "verilator_bin=",
            f"for candidate in {shlex.quote(str(fake))} /usr/local/bin/verilator /usr/bin/verilator; do",
            '  if [ -x "$candidate" ]; then verilator_bin=$candidate; break; fi',
            "done",
            'if [ -z "$verilator_bin" ]; then verilator_bin=$(command -v verilator || true); fi',
            'if [ -n "$verilator_bin" ]; then',
            '  export PATH="$(dirname "$verilator_bin"):$PATH"',
            '  export VERILATOR="$verilator_bin"',
            '  verilator_root="$(dirname "$(dirname "$verilator_bin")")/share/verilator"',
            '  if [ -d "$verilator_root" ]; then export VERILATOR_ROOT="$verilator_root"; fi',
            "fi",
            'printf "PATH=%s\\n" "$PATH"',
            'printf "VERILATOR=%s\\n" "${VERILATOR-}"',
            'printf "ROOT=%s\\n" "${VERILATOR_ROOT-}"',
            "command -v verilator",
        ])
        result = subprocess.run(["bash", "-c", setup], capture_output=True, text=True,
                                env={"PATH": "/usr/bin:/bin", "HOME": self.directory.name})
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f"PATH={bindir}:", result.stdout)
        self.assertIn(f"VERILATOR={fake}", result.stdout)
        self.assertIn(f"ROOT={share}", result.stdout)
        self.assertIn(str(fake), result.stdout)
        script, _ = jobs.remote_script(
            commit="c" * 40, host="chip-30x0-ai-dev", home="/home/u", label="sim",
            command=["make", "sim-fes-pong"], stamp="20261227T000000Z",
            origin="https://github.com/fes-system/fes.git")
        self.assertIn("/data/fes-verilator/bin/verilator", script)
        self.assertIn("/usr/local/bin/verilator", script)
        self.assertIn('export PATH="$(dirname "$verilator_bin"):$PATH"', script)
        self.assertIn('export VERILATOR="$verilator_bin"', script)
        with mock.patch.object(jobs, "find_verilator", return_value=str(fake)):
            job_env = jobs.job_environment(2)
        self.assertEqual(job_env["VERILATOR"], str(fake))
        self.assertTrue(job_env["PATH"].startswith(str(bindir.resolve()) + os.pathsep)
                        or job_env["PATH"].startswith(str(bindir) + os.pathsep))
        self.assertEqual(job_env["VERILATOR_ROOT"], str(share.resolve()))

    def test_remote_yield_failover_excludes_the_yielding_host(self):
        calls = []

        def select(asked, deadline, **kwargs):
            calls.append((asked, kwargs.get("exclude")))
            if len(calls) == 1:
                return "powerboat", [{"host": "powerboat", "home": "/h"}]
            return "fes-hetzner", [{"host": "fes-hetzner", "home": "/h"}]

        def process(code):
            child = mock.Mock()
            child.poll.return_value = code
            child.returncode = code
            child.pid = 1
            return child

        with mock.patch.object(jobs, "_select_host", side_effect=select), \
                mock.patch.object(jobs, "resolve_pushed", return_value="a" * 40), \
                mock.patch.object(jobs.subprocess, "check_output", return_value="https://example.invalid/repo"), \
                mock.patch.object(jobs, "remote_script", return_value=("script", "/fake/run")), \
                mock.patch.object(jobs, "local_host", return_value="none"), \
                mock.patch.object(jobs, "notify"), \
                mock.patch.object(jobs, "_dispatch", side_effect=[process(76), process(0)]):
            self.assertEqual(jobs.remote("auto", "HEAD", "", ["true"]), 0)
        self.assertEqual(calls[1][1], frozenset({"powerboat"}))

    def test_job_environment_caps_parallelism(self):
        with mock.patch.dict(os.environ, {"MAKEFLAGS": ""}, clear=False):
            env = jobs.job_environment(3)
        self.assertEqual(env[vt.JOBS_ENV], "3")
        self.assertEqual(env["MAKEFLAGS"], "-j3")
        for before, want in (
            ("n", "n -j3"),
            ("rn -- VERILATOR=true", "rn -j3 -- VERILATOR=true"),
            (" -- VERILATOR=verilator", "-j3 -- VERILATOR=verilator"),
            ("-- VERILATOR=verilator", "-j3 -- VERILATOR=verilator"),
            ("-n -j8", "-n -j3"),
            ("-n --jobs=4 -- FOO=bar", "-n -j3 -- FOO=bar"),
        ):
            with self.subTest(makeflags=before), mock.patch.dict(os.environ, {"MAKEFLAGS": before}, clear=False):
                env = jobs.job_environment(3)
                self.assertEqual(env["MAKEFLAGS"], want)

    def test_make_shell_skips_lease_on_dry_run(self):
        from scripts import verilator_make_shell as shell
        for dry in ("n", "rn", "-n", "n -- VERILATOR=true", "--dry-run", "--just-print", "--recon"):
            with self.subTest(dry=dry):
                self.assertTrue(shell.is_make_dry_run(dry))
        for live in ("", "r", "-j4", "--no-print-directory", "-- VERILATOR=n", "-fn"):
            with self.subTest(live=live):
                self.assertFalse(shell.is_make_dry_run(live))
        with mock.patch.dict(os.environ, {"MAKEFLAGS": "n -- VERILATOR=true"}, clear=False), \
             mock.patch.object(shell.vt, "lease_required", return_value=True), \
             mock.patch.object(shell.vt, "held_verilator_lease", return_value=None), \
             mock.patch.object(shell.os, "execv") as execv, \
             mock.patch.object(shell.os, "execvp", side_effect=SystemExit(0)) as execvp:
            with self.assertRaises(SystemExit):
                shell.main(["-c", "build/sim/fes-m68000/pins/Vm68000"])
        execv.assert_not_called()
        execvp.assert_called_once_with("bash", ["bash", "-c", "build/sim/fes-m68000/pins/Vm68000"])

    def test_make_shell_detects_sim_lines_and_skips_probes(self):
        from scripts import verilator_make_shell as shell
        self.assertTrue(shell.is_sim_line('verilator --cc --build top.v'))
        self.assertTrue(shell.is_sim_line('python3 scripts/sim_fes_ramtest.py'))
        self.assertTrue(shell.is_sim_line('build/sim/pong/Vpong_game'))
        self.assertFalse(shell.is_sim_line('verilator --version'))
        self.assertFalse(shell.is_sim_line('python3 scripts/verilator_waivers.py verilator'))
