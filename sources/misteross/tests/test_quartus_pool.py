"""Host-owned Quartus pools: file precedence, fail closed, shared locks, RSS."""
import contextlib
import errno
import fcntl
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import time
from types import SimpleNamespace
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import quartus_pool_compat as compat  # noqa: E402
from scripts import quartus_jobs  # noqa: E402
from scripts import quartus_tools as qt  # noqa: E402


def _pool_text(*, pro, lite, peak_pro=26, peak_lite=6, ram=62, reserve=8, hostname=None) -> str:
    host = f'hostname = "{hostname}"\n' if hostname else ""
    return (
        f"{host}"
        f"ram_gib = {ram}\n"
        f"reserve_gib = {reserve}\n"
        f"\n"
        f"[peak_rss_gib]\n"
        f"pro = {peak_pro}\n"
        f"lite = {peak_lite}\n"
        f"\n"
        f"[slots]\n"
        f"pro = {pro}\n"
        f"lite = {lite}\n"
    )


class HostPoolTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        # A pool file already on this machine must not leak into these cases.
        self.env = mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: ""})
        self.env.start()
        self.addCleanup(self.env.stop)

    def write(self, name: str, text: str) -> Path:
        path = self.root / name
        path.write_text(text)
        return path

    def test_candidates_are_env_then_home_then_etc(self):
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: ""}):
            os.environ.pop(qt.POOL_FILE_ENV, None)
            self.assertEqual(qt.pool_file_candidates(), (
                Path.home() / ".config" / "fes" / "quartus-pool.toml",
                Path("/etc/fes/quartus-pool.toml"),
            ))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: "/var/tmp/quartus-pool.toml"}):
            self.assertEqual(qt.pool_file_candidates(), (Path("/var/tmp/quartus-pool.toml"),))

    def test_the_first_existing_default_file_wins_over_the_in_repo_table(self):
        home = self.write("home.toml", _pool_text(pro='["/slots/home-pro.lock"]', lite="1"))
        etc = self.write("etc.toml", _pool_text(pro='["/slots/etc-pro.lock"]', lite="1"))
        with mock.patch.object(qt, "pool_file_candidates", return_value=(home, etc)), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            self.assertEqual(qt.lease_pool("pro"), ("/slots/home-pro.lock",))
            self.assertEqual(qt.lease_pool("lite"), (qt.canonical_slot("lite", 1),))
            self.assertEqual(qt.peak_rss_gib("pro"), 26)
            # The file describes this machine. Another host stays on the in-repo table.
            self.assertEqual(qt.lease_pool("pro", "powerboat")[-1], "/tmp/lander-quartus-powerboat-pro.lock")
        home.unlink()
        with mock.patch.object(qt, "pool_file_candidates", return_value=(home, etc)), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            self.assertEqual(qt.lease_pool("pro"), ("/slots/etc-pro.lock",))

    def test_the_env_file_wins_and_a_missing_env_file_does_not_fall_through(self):
        chosen = self.write("env.toml", _pool_text(
            pro='["/slots/env-pro.lock", "/slots/env-pro-2.lock"]', lite="3", hostname="fes-gcp-burst"))
        missing = self.root / "missing.toml"
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(chosen)}), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            self.assertEqual(qt.lease_pool("pro"), ("/slots/env-pro.lock", "/slots/env-pro-2.lock"))
            self.assertEqual(qt.lease_pool("lite"), (
                qt.canonical_slot("lite", 1), qt.canonical_slot("lite", 2), qt.canonical_slot("lite", 3)))
            # In-repo burst pro is pro-1 and pro-2. The file replaced pro-1's path.
            self.assertNotEqual(qt.lease_pool("pro"), qt.LEASE_POOLS["fes-gcp-burst"]["pro"])
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(missing)}):
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                qt.lease_pool("pro", "fes-gcp-burst")
        self.assertIn(str(missing), str(caught.exception))
        self.assertNotIn("fes-quartus-pro-1", str(caught.exception))

    def test_a_replaced_lease_table_ignores_the_host_file(self):
        # The embedding the lease tests already use: private slots, no host file.
        chosen = self.write("env.toml", _pool_text(pro='["/slots/env-pro.lock"]', lite="1"))
        private = {"pro": ("/tmp/private-pro.lock",), "lite": ("/tmp/private-lite.lock",)}
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(chosen)}), \
                mock.patch.object(qt, "LEASE_POOLS", {}), \
                mock.patch.object(qt, "DEFAULT_POOL", private), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            self.assertEqual(qt.lease_pool("pro"), ("/tmp/private-pro.lock",))

    def test_an_unknown_host_is_refused_until_it_opts_in(self):
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            qt.lease_pool("pro", "not-a-build-host")
        message = str(caught.exception)
        self.assertIn("not-a-build-host", message)
        self.assertIn(qt.ALLOW_UNLISTED_ENV, message)
        self.assertIn(qt.canonical_slot("pro", 1), message)
        with mock.patch.dict(os.environ, {qt.ALLOW_UNLISTED_ENV: "1"}):
            self.assertEqual(qt.lease_pool("pro", "not-a-build-host"), qt.DEFAULT_POOL["pro"])
            self.assertEqual(qt.lease_pool("lite", "not-a-build-host"), (qt.canonical_slot("lite", 1),))

    def test_a_pool_file_for_another_machine_is_refused(self):
        chosen = self.write("wrong.toml", _pool_text(
            pro="2", lite="1", hostname="powerboat"))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(chosen)}), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                qt.lease_pool("pro")
        self.assertIn("powerboat", str(caught.exception))
        self.assertIn("fes-gcp-burst", str(caught.exception))

    def test_a_pool_file_rejects_slot_zero_and_a_peak_that_cannot_fit(self):
        legacy = self.write("legacy.toml", _pool_text(pro='["/tmp/fes-quartus-pro-0.lock"]', lite="1"))
        huge = self.write("huge.toml", _pool_text(pro="2", lite="1", peak_pro=55, ram=62, reserve=8))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(legacy)}):
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                qt.lease_pool("pro", "fes-gcp-burst")
        self.assertIn("slot 0", str(caught.exception))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(huge)}):
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                qt.read_host_pool()
        self.assertIn("does not fit", str(caught.exception))

    def test_default_pool_shares_the_burst_slots(self):
        burst = qt.LEASE_POOLS["fes-gcp-burst"]
        for edition in ("pro", "lite"):
            shared = qt.canonical_slot(edition, 1)
            self.assertEqual(qt.DEFAULT_POOL[edition], (shared,))
            self.assertEqual(burst[edition][0], shared)
            self.assertNotIn(qt.legacy_unlisted_lock(edition), burst[edition])
            self.assertNotIn(qt.legacy_unlisted_lock(edition), qt.DEFAULT_POOL[edition])
        # Powerboat's first Pro slot is the same canonical path. chip's Pro slot
        # is Lander's lock; slot 0 is mapped onto that by the compat script.
        self.assertEqual(qt.LEASE_POOLS["powerboat"]["pro"][0], qt.canonical_slot("pro", 1))
        self.assertNotEqual(qt.LEASE_POOLS["chip-30x0-ai-dev"]["pro"][0], qt.canonical_slot("pro", 1))
        burst_file = self.write("burst.toml", _pool_text(pro="2", lite="3", hostname="fes-gcp-burst"))
        self.assertEqual(qt.parse_host_pool(burst_file).slots, qt.LEASE_POOLS["fes-gcp-burst"])

    def test_admission_reserves_the_measured_de25_pro_peak(self):
        absent = (self.root / "no-home.toml", self.root / "no-etc.toml")
        gib = 1024 ** 2
        burst = {"host": "fes-gcp-burst", "free": 1, "available_kib": 20 * gib, "reserved_kib": 0}
        powerboat = {"host": "powerboat", "free": 1, "available_kib": 19 * gib, "reserved_kib": 0}
        chip_ok = {"host": "chip-30x0-ai-dev", "free": 1, "available_kib": 10 * gib, "reserved_kib": 0}
        chip_short = {"host": "chip-30x0-ai-dev", "free": 1, "available_kib": 8 * gib, "reserved_kib": 0}

        # Default in-repo reservations must not depend on a pool file installed on this machine.
        with mock.patch.object(qt, "pool_file_candidates", return_value=absent):
            self.assertEqual(qt.PEAK_RSS_GIB["pro"], 9)
            self.assertEqual(qt.peak_rss_gib("pro", "fes-gcp-burst"), 26)
            self.assertEqual(qt.peak_rss_gib("pro", "powerboat"), 26)
            self.assertEqual(qt.peak_rss_gib("pro", "chip-30x0-ai-dev"), 9)
            self.assertEqual(qt.peak_rss_gib("lite", "fes-gcp-burst"), 6)
            with mock.patch.dict(os.environ, {qt.ALLOW_UNLISTED_ENV: "1"}):
                self.assertEqual(qt.resolve_pool("one-off-host").peaks["pro"], 9)
            self.assertIn("26 GiB needed", quartus_jobs.not_ready_reason(burst, "pro"))
            self.assertIn("26 GiB needed", quartus_jobs.not_ready_reason(powerboat, "pro"))
            self.assertIsNone(quartus_jobs.not_ready_reason(chip_ok, "pro"))
            self.assertIn("9 GiB needed", quartus_jobs.not_ready_reason(chip_short, "pro"))

        # A host file can override the reservation for the local host without affecting others.
        chosen = self.write("peaks.toml", _pool_text(pro="2", lite="1", peak_pro=27, hostname="fes-gcp-burst"))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(chosen)}), \
                mock.patch.object(qt.socket, "gethostname", return_value="fes-gcp-burst"):
            self.assertEqual(qt.peak_rss_gib("pro"), 27)
            self.assertEqual(qt.lease_pool("pro")[0], qt.canonical_slot("pro", 1))
            self.assertIn("27 GiB needed", quartus_jobs.not_ready_reason(burst, "pro"))
            self.assertEqual(qt.peak_rss_gib("pro", "powerboat"), 26)

        pb_override = self.write("pb-peaks.toml", _pool_text(pro="2", lite="1", peak_pro=20, hostname="powerboat"))
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: str(pb_override)}), \
                mock.patch.object(qt.socket, "gethostname", return_value="powerboat"):
            self.assertEqual(qt.peak_rss_gib("pro"), 20)
            self.assertEqual(qt.peak_rss_gib("pro", "powerboat"), 20)
            self.assertIn("20 GiB needed", quartus_jobs.not_ready_reason(powerboat, "pro"))
            self.assertEqual(qt.peak_rss_gib("pro", "fes-gcp-burst"), 26)
            self.assertEqual(qt.peak_rss_gib("pro", "chip-30x0-ai-dev"), 9)


class AdmissionBudgetTests(unittest.TestCase):
    """Admission arithmetic with injected memory, process and slot state."""

    GIB_KIB = 1024 * 1024

    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.slot = self.root / "pro-next"
        self.slot.touch()
        self.pool = qt.QuartusPool(
            slots={"pro": ("/fake/pro-1", "/fake/pro-2"), "lite": ("/fake/lite-1",)},
            peaks={"pro": 26, "lite": 6}, ram_gib=62, reserve_gib=20, hostname="powerboat")

    def attempt(self, *, available_gib: int, job_peaks_gib: dict[int, int], rss_gib: dict[int, int],
                command=None):
        """Run real admit() against fake meminfo and fake held-job observations."""
        stderr = io.StringIO()
        ticks = iter((0.0, 0.0, 2.0))
        with mock.patch.object(quartus_jobs.quartus_tools, "resolve_pool", return_value=self.pool), \
                mock.patch.object(quartus_jobs, "_mem_available_kib",
                                  return_value=available_gib * self.GIB_KIB), \
                mock.patch.object(quartus_jobs, "_running_job_peaks_kib",
                                  return_value={pid: peak * self.GIB_KIB
                                                for pid, peak in job_peaks_gib.items()}), \
                mock.patch.object(quartus_jobs, "_tree_rss_kib",
                                  side_effect=lambda pid: rss_gib.get(pid, 0) * self.GIB_KIB), \
                mock.patch.object(quartus_jobs, "_start_time", return_value="fake-start"), \
                mock.patch.object(quartus_jobs, "ADMISSION_LOCK", str(self.root / "admission.lock")), \
                mock.patch.object(quartus_jobs, "ADMISSION_WAITERS", str(self.root / "waiters")), \
                mock.patch.object(quartus_jobs, "ADMISSION_RETRY_SECONDS", 0), \
                mock.patch.object(quartus_jobs.time, "monotonic", side_effect=lambda: next(ticks)), \
                mock.patch.object(quartus_jobs.time, "sleep"), \
                contextlib.redirect_stderr(stderr):
            admitted = quartus_jobs.admit("pro", str(self.slot), deadline=1.0, command=command)
        return admitted, stderr.getvalue()

    def test_powerboat_two_pro_jobs_preserve_reserve_while_first_is_still_growing(self):
        # MemAvailable exceeds the two 26 GiB peaks, but the first job has not
        # grown yet: its full 26 GiB is still outstanding growth.
        admitted, message = self.attempt(available_gib=62, job_peaks_gib={101: 26}, rss_gib={101: 0})

        self.assertFalse(admitted)
        self.assertIn("62.0 GiB available", message)
        self.assertIn("26.0 GiB reserved by running jobs", message)
        self.assertIn("20 GiB host reserve", message)
        self.assertIn("26 GiB needed", message)
        self.assertIn("committed peaks would be 52 GiB, above the 42 GiB pool cap", message)

    def test_powerboat_pool_cap_blocks_second_pro_even_when_first_reached_peak(self):
        # With the first job at peak, live memory alone would allow another
        # Pro job. The 38 GiB pool cap still prevents 52 GiB of commitments.
        admitted, message = self.attempt(available_gib=62, job_peaks_gib={101: 26}, rss_gib={101: 26})

        self.assertFalse(admitted)
        self.assertIn("0.0 GiB reserved by running jobs", message)
        self.assertIn("committed peaks would be 52 GiB, above the 42 GiB pool cap", message)

    def test_powerboat_admits_one_pro_job_at_the_reserve_boundary(self):
        admitted, message = self.attempt(available_gib=46, job_peaks_gib={}, rss_gib={})

        self.assertTrue(admitted)
        self.assertEqual(message, "")

    def test_small_probe_fits_alongside_full_pro_fit(self):
        admitted, message = self.attempt(
            available_gib=62, job_peaks_gib={101: 26}, rss_gib={101: 26},
            command=["quartus_sh", "--version"])

        self.assertTrue(admitted, message)
        metadata = json.loads(quartus_jobs._holder_metadata_path(str(self.slot)).read_text())
        self.assertEqual(metadata["class"], "identity-probe")
        self.assertEqual(metadata["reserved_peak_gib"], 1)

    def test_unknown_command_cannot_claim_identity_probe_reservation(self):
        admitted, message = self.attempt(
            available_gib=62, job_peaks_gib={101: 26}, rss_gib={101: 26},
            command=["sh", "-c", "quartus_sh --version"])

        self.assertFalse(admitted)
        self.assertIn("26 GiB needed", message)

    def test_peak_growth_promotes_small_holder_to_full_peak(self):
        workload = quartus_jobs.quartus_workloads.classify(["quartus_sh", "--version"], "pro", 26)
        slot = self.root / "growth.lock"
        slot.touch()
        with mock.patch.object(quartus_jobs, "_start_time", return_value="owned-start"), \
                mock.patch.object(quartus_jobs.quartus_tools, "peak_rss_gib", return_value=26):
            quartus_jobs._write_holder_metadata(str(slot), "pro", workload)
            quartus_jobs._update_holder_growth(str(slot), "pro", workload, 2 * self.GIB_KIB)

        metadata = json.loads(quartus_jobs._holder_metadata_path(str(slot)).read_text())
        self.assertEqual((metadata["class"], metadata["reserved_peak_gib"]), ("observed-growth", 2))
        self.assertEqual(metadata["evidence"]["kind"], "observed-peak-growth")

    def test_stale_and_old_format_holder_metadata_use_full_peak(self):
        slot = self.root / "stale.lock"
        slot.touch()
        path = quartus_jobs._holder_metadata_path(str(slot))
        path.write_text(json.dumps({"pid": 42, "start_time": "old", "stage": "fit", "reserved_peak_gib": 1}))
        with mock.patch.object(quartus_jobs, "_start_time", return_value="new"), \
                mock.patch.object(quartus_jobs, "_process_tree_tools", return_value=set()):
            peak = quartus_jobs._holder_peak_gib(str(slot), 42, "pro", 26, 12)
        self.assertEqual(peak, 26)

    def test_worker_and_dispatch_probe_read_new_metadata_and_conservatively_read_old_format(self):
        slot = self.root / "probe.lock"
        slot.touch()
        holder = subprocess.Popen(["flock", str(slot), "sleep", "20"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(str(slot)) and time.monotonic() < deadline:
            time.sleep(0.02)
        self.assertIn(holder.pid, qt.flock_holders(str(slot)))
        path = quartus_jobs._holder_metadata_path(str(slot))
        config = {"slots": [str(slot)], "peaks": {str(slot): {"edition": "pro", "full_peak_gib": 26}},
                  "waiters": str(self.root / "waiters"), "projects": str(self.root),
                  "pool_cap_kib": 42 * self.GIB_KIB}
        command = [sys.executable, "-c", quartus_jobs.PROBE, json.dumps(config)]

        old_format = {"pid": holder.pid, "start_time": quartus_jobs._start_time(holder.pid),
                      "reserved_peak_gib": 1}
        path.write_text(json.dumps(old_format))
        old_probe = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(quartus_jobs._holder_peak_gib(str(slot), holder.pid, "pro", 26), 26)
        self.assertEqual(old_probe["committed_kib"], 26 * self.GIB_KIB)

        current = {"schema_version": 1, "pid": holder.pid,
                   "start_time": quartus_jobs._start_time(holder.pid), "edition": "pro",
                   "class": "identity-probe", "reserved_peak_gib": 1,
                   "evidence": {"kind": "recorded-rss-measurement"}}
        path.write_text(json.dumps(current))
        new_probe = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(quartus_jobs._holder_peak_gib(str(slot), holder.pid, "pro", 26), 1)
        self.assertEqual(new_probe["committed_kib"], self.GIB_KIB)

        # A syntactically current record still cannot claim a reduced full class.
        forged_full = {**current, "class": "full-pro"}
        path.write_text(json.dumps(forged_full))
        forged_probe = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(quartus_jobs._holder_peak_gib(str(slot), holder.pid, "pro", 26), 26)
        self.assertEqual(forged_probe["committed_kib"], 26 * self.GIB_KIB)


_IPGEN_THEN_SYN = """\
Info: Running Quartus Prime IP Generation
Info: Quartus Prime IP Generation was successful. 0 errors, 2 warnings
Info: Running Quartus Prime Analysis & Synthesis
"""

_FLOW_REPORT_PAST_IPGEN = """\
Quartus Prime IP Generation                         Successful - Tue Dec 15 20:00:00 2026
Analysis & Synthesis                                In progress - Tue Dec 15 20:12:00 2026
"""


class ProStageAdmissionTests(unittest.TestCase):
    """Stage bookings at the Powerboat 62/20/26 figures."""

    GIB_KIB = 1024 * 1024

    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.slot = self.root / "pro-next"
        self.slot.touch()
        self.held = self.root / "pro-held.lock"
        self.held.touch()
        self.pool = qt.QuartusPool(
            slots={"pro": (str(self.held), str(self.slot)), "lite": (str(self.root / "lite.lock"),)},
            peaks={"pro": 26, "lite": 6}, ram_gib=62, reserve_gib=20, hostname="powerboat",
            fit_peaks={"pro": 12})

    def write_holder(self, *, pid=101, start="held-start", stage="ipgen",
                     reserved=26, job_class="full-pro"):
        quartus_jobs._holder_metadata_path(str(self.held)).write_text(json.dumps({
            "schema_version": 1, "pid": pid, "start_time": start, "edition": "pro",
            "class": job_class, "reserved_peak_gib": reserved, "stage": stage,
            "evidence": {"kind": "conservative-fallback", "reason": "test"},
        }))

    def booked_gib(self, *, start="held-start", tools=(), holders=frozenset({101})):
        def starts(pid):
            return start if pid == 101 else "other"

        with mock.patch.object(quartus_jobs.quartus_tools, "lease_pool",
                               side_effect=lambda name, host=None: self.pool.slots[name]), \
                mock.patch.object(quartus_jobs.quartus_tools, "peak_rss_gib",
                                  side_effect=lambda name, host=None: self.pool.peaks[name]), \
                mock.patch.object(quartus_jobs.quartus_tools, "fit_peak_gib",
                                  side_effect=lambda name, host=None: self.pool.fit_peaks.get(name, self.pool.peaks[name])), \
                mock.patch.object(quartus_jobs.quartus_tools, "flock_holders",
                                  side_effect=lambda path: set(holders) if path == str(self.held) else set()), \
                mock.patch.object(quartus_jobs, "_start_time", side_effect=starts), \
                mock.patch.object(quartus_jobs, "_process_tree_tools", return_value=set(tools)), \
                mock.patch.object(quartus_jobs, "_ancestors_of", return_value=[]), \
                mock.patch.object(quartus_jobs, "ADMISSION_WAITERS", str(self.root / "waiters")):
            peaks = quartus_jobs._running_job_peaks_kib(str(self.slot))
        return {pid: gib // self.GIB_KIB for pid, gib in peaks.items()}

    def admit_second(self, peaks_gib):
        stderr = io.StringIO()
        ticks = iter((0.0, 0.0, 2.0))
        rss = {pid: peak for pid, peak in peaks_gib.items()}
        with mock.patch.object(quartus_jobs.quartus_tools, "resolve_pool", return_value=self.pool), \
                mock.patch.object(quartus_jobs, "_mem_available_kib", return_value=62 * self.GIB_KIB), \
                mock.patch.object(quartus_jobs, "_running_job_peaks_kib",
                                  return_value={pid: peak * self.GIB_KIB for pid, peak in peaks_gib.items()}), \
                mock.patch.object(quartus_jobs, "_tree_rss_kib",
                                  side_effect=lambda pid: rss.get(pid, 0) * self.GIB_KIB), \
                mock.patch.object(quartus_jobs, "_start_time", return_value="new-job"), \
                mock.patch.object(quartus_jobs, "ADMISSION_LOCK", str(self.root / "admission.lock")), \
                mock.patch.object(quartus_jobs, "ADMISSION_WAITERS", str(self.root / "waiters")), \
                mock.patch.object(quartus_jobs, "ADMISSION_RETRY_SECONDS", 0), \
                mock.patch.object(quartus_jobs.time, "monotonic", side_effect=lambda: next(ticks)), \
                mock.patch.object(quartus_jobs.time, "sleep"), \
                contextlib.redirect_stderr(stderr):
            admitted = quartus_jobs.admit("pro", str(self.slot), deadline=1.0, command=[])
        return admitted, stderr.getvalue()

    def test_one_job_in_ipgen_refuses_a_second_pro_job(self):
        self.write_holder(stage="ipgen")
        self.assertEqual(self.booked_gib(tools={"quartus_ipgenerate"}), {101: 26})
        admitted, message = self.admit_second({101: 26})
        self.assertFalse(admitted)
        self.assertIn("committed peaks would be 52 GiB, above the 42 GiB pool cap", message)

    def test_one_job_past_ipgen_admits_a_second_pro_job(self):
        self.write_holder(stage="fit")
        self.assertEqual(self.booked_gib(tools={"quartus_fit"}), {101: 12})
        admitted, message = self.admit_second({101: 12})
        self.assertTrue(admitted, message)
        self.assertEqual(message, "")

    def test_a_live_ipgenerate_keeps_the_ipgen_booking_when_the_marker_says_fit(self):
        self.write_holder(stage="fit")
        self.assertEqual(self.booked_gib(tools={"quartus_ipgenerate", "quartus_sh"}), {101: 26})
        admitted, _message = self.admit_second({101: 26})
        self.assertFalse(admitted)

    def test_fit_growth_survives_the_ipgen_high_water_and_a_later_drop(self):
        # The reported peak stays at the IP-generation high water. Growth for
        # the fit stage is separate, so 18 GiB of fit RSS raises the booking
        # and a later drop does not put it back to 12. A new ipgenerate books
        # the ipgen peak again.
        workload = {"class": "full-pro", "reserved_peak_gib": 26, "stage": "ipgen",
                    "evidence": {"kind": "conservative-fallback", "reason": "test"}}
        slot = self.root / "stage-growth.lock"
        slot.touch()
        gib = self.GIB_KIB
        with mock.patch.object(quartus_jobs, "_start_time", return_value="owned-start"), \
                mock.patch.object(quartus_jobs.quartus_tools, "peak_rss_gib", return_value=26), \
                mock.patch.object(quartus_jobs.quartus_tools, "fit_peak_gib", return_value=12):
            quartus_jobs._write_holder_metadata(str(slot), "pro", workload)
            reporting, stage_rss, seen = quartus_jobs._observe_job_rss(
                workload, 26 * gib, reporting_kib=0, stage_kib=0, stage_seen=None,
                slot=str(slot), edition="pro")
            self.assertEqual(workload["class"], "full-pro")
            workload["stage"] = "fit"
            quartus_jobs._set_holder_stage(str(slot), "fit")
            reporting, stage_rss, seen = quartus_jobs._observe_job_rss(
                workload, 10 * gib, reporting_kib=reporting, stage_kib=stage_rss,
                stage_seen=seen, slot=str(slot), edition="pro")
            self.assertEqual((workload["class"], workload["reserved_peak_gib"]), ("full-pro", 26))
            reporting, stage_rss, seen = quartus_jobs._observe_job_rss(
                workload, 18 * gib, reporting_kib=reporting, stage_kib=stage_rss,
                stage_seen=seen, slot=str(slot), edition="pro")
            self.assertEqual(reporting, 26 * gib)
            self.assertEqual((workload["class"], workload["reserved_peak_gib"]), ("observed-growth", 18))
            quartus_jobs._observe_job_rss(
                workload, 8 * gib, reporting_kib=reporting, stage_kib=stage_rss,
                stage_seen=seen, slot=str(slot), edition="pro")
            self.assertEqual(workload["reserved_peak_gib"], 18)
        metadata = json.loads(quartus_jobs._holder_metadata_path(str(slot)).read_text())
        self.assertEqual(metadata["stage"], "fit")
        self.assertEqual((metadata["class"], metadata["reserved_peak_gib"]), ("observed-growth", 18))
        with mock.patch.object(quartus_jobs, "_start_time", return_value="owned-start"), \
                mock.patch.object(quartus_jobs, "_process_tree_tools", return_value={"quartus_fit"}):
            self.assertEqual(quartus_jobs._holder_peak_gib(str(slot), os.getpid(), "pro", 26, 12), 18)
        with mock.patch.object(quartus_jobs, "_start_time", return_value="owned-start"), \
                mock.patch.object(quartus_jobs, "_process_tree_tools", return_value={"quartus_ipgenerate"}):
            self.assertEqual(quartus_jobs._holder_peak_gib(str(slot), os.getpid(), "pro", 26, 12), 26)

    def test_a_stale_stage_marker_is_ignored(self):
        self.write_holder(stage="fit", start="dead-start")
        # The lock holder is a different process lifetime. The fit marker does
        # not lower the booking, and with no live post-ipgen tool the charge
        # stays at the ipgen peak.
        self.assertEqual(self.booked_gib(start="reused-start", tools={"bash"}), {101: 26})
        admitted, message = self.admit_second({101: 26})
        self.assertFalse(admitted)
        self.assertIn("52 GiB", message)

    def test_a_crashed_jobs_stage_marker_adds_no_booking(self):
        self.write_holder(stage="fit")
        self.assertEqual(self.booked_gib(holders=frozenset()), {})
        admitted, message = self.admit_second({})
        self.assertTrue(admitted, message)

    def test_legacy_pro_peak_is_the_ipgen_booking(self):
        path = self.root / "legacy.toml"
        path.write_text(_pool_text(
            pro='["/slots/pro-1.lock", "/slots/pro-2.lock"]', lite="1",
            peak_pro=26, ram=62, reserve=20))
        pool = qt.parse_host_pool(path)
        self.assertEqual(pool.peaks["pro"], 26)
        self.assertEqual(pool.fit_peaks["pro"], 12)
        self.assertNotIn("[pro]", path.read_text())

    def test_explicit_pro_stage_keys_match_the_legacy_peak(self):
        path = self.root / "staged.toml"
        path.write_text(
            _pool_text(pro="2", lite="1", peak_pro=26, ram=62, reserve=20)
            + "\n[pro]\nipgen_peak_gib = 26\nfit_peak_gib = 12\n")
        pool = qt.parse_host_pool(path)
        self.assertEqual((pool.peaks["pro"], pool.fit_peaks["pro"]), (26, 12))
        smaller_fit = self.root / "fit-11.toml"
        smaller_fit.write_text(
            _pool_text(pro="2", lite="1", peak_pro=26, ram=62, reserve=20)
            + "\n[pro]\nfit_peak_gib = 11\n")
        self.assertEqual(qt.parse_host_pool(smaller_fit).fit_peaks["pro"], 11)
        chip = self.root / "chip.toml"
        chip.write_text(_pool_text(pro="1", lite="1", peak_pro=9, peak_lite=6, ram=23, reserve=8))
        self.assertEqual(qt.parse_host_pool(chip).fit_peaks["pro"], 9)

    def test_pro_stage_keys_reject_a_mismatch_or_a_fit_above_ipgen(self):
        mismatch = self.root / "mismatch.toml"
        mismatch.write_text(
            _pool_text(pro="2", lite="1", peak_pro=26, ram=62, reserve=20)
            + "\n[pro]\nipgen_peak_gib = 20\nfit_peak_gib = 12\n")
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            qt.parse_host_pool(mismatch)
        self.assertIn("ipgen booking", str(caught.exception))
        huge_fit = self.root / "huge-fit.toml"
        huge_fit.write_text(
            _pool_text(pro="2", lite="1", peak_pro=26, ram=62, reserve=20)
            + "\n[pro]\nfit_peak_gib = 30\n")
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            qt.parse_host_pool(huge_fit)
        self.assertIn("above the 26 GiB ipgen peak", str(caught.exception))

    def test_flow_log_past_ipgen_needs_a_later_module_and_ignores_a_reopened_ipgenerate(self):
        self.assertTrue(quartus_jobs.flow_log_past_ipgen(_IPGEN_THEN_SYN))
        self.assertTrue(quartus_jobs.flow_log_past_ipgen(_FLOW_REPORT_PAST_IPGEN))
        self.assertFalse(quartus_jobs.flow_log_past_ipgen(
            "Info: Quartus Prime IP Generation was successful. 0 errors, 0 warnings\n"))
        self.assertFalse(quartus_jobs.flow_log_past_ipgen(
            _IPGEN_THEN_SYN + "Info: Running Quartus Prime IP Generation\n"))

    def test_a_flow_report_from_before_the_job_does_not_count(self):
        old = self.root / "golden_top.flow.rpt"
        old.write_text(_FLOW_REPORT_PAST_IPGEN)
        os.utime(old, (time.time() - 3600, time.time() - 3600))
        cursor = quartus_jobs._FlowCursor(time.time())
        self.assertFalse(cursor.past_ipgen([old]))
        fresh = self.root / "job.log"
        fresh.write_text(_IPGEN_THEN_SYN)
        self.assertTrue(quartus_jobs._FlowCursor(time.time() - 5).past_ipgen([fresh]))

    def test_table_fallback_uses_the_same_fit_default(self):
        with mock.patch.dict(os.environ, {qt.POOL_FILE_ENV: ""}), \
                mock.patch.object(qt, "pool_file_candidates", return_value=(self.root / "absent.toml",)):
            self.assertEqual(qt.fit_peak_gib("pro", "powerboat"), 12)
            self.assertEqual(qt.fit_peak_gib("pro", "chip-30x0-ai-dev"), 9)
            self.assertEqual(qt.peak_rss_gib("pro", "powerboat"), 26)

    def test_the_host_probe_books_fit_for_a_live_marker_and_ignores_a_stale_one(self):
        holder = subprocess.Popen(["flock", str(self.held), "sleep", "20"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while holder.pid not in qt.flock_holders(str(self.held)) and time.monotonic() < deadline:
            time.sleep(0.02)
        self.assertIn(holder.pid, qt.flock_holders(str(self.held)))
        path = quartus_jobs._holder_metadata_path(str(self.held))
        config = {"slots": [str(self.held)],
                  "peaks": {str(self.held): {"edition": "pro", "full_peak_gib": 26, "fit_peak_gib": 12}},
                  "waiters": str(self.root / "waiters"), "projects": str(self.root),
                  "pool_cap_kib": 42 * self.GIB_KIB}
        command = [sys.executable, "-c", quartus_jobs.PROBE, json.dumps(config)]
        current = {"schema_version": 1, "pid": holder.pid,
                   "start_time": quartus_jobs._start_time(holder.pid), "edition": "pro",
                   "class": "full-pro", "reserved_peak_gib": 26, "stage": "fit",
                   "evidence": {"kind": "conservative-fallback"}}
        path.write_text(json.dumps(current))
        live = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(live["committed_kib"], 12 * self.GIB_KIB)
        path.write_text(json.dumps(dict(current, start_time="stale")))
        stale = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(stale["committed_kib"], 26 * self.GIB_KIB)
        grown = dict(current, **{"class": "observed-growth", "reserved_peak_gib": 18,
                                 "evidence": {"kind": "observed-peak-growth"}})
        path.write_text(json.dumps(grown))
        grown_probe = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(grown_probe["committed_kib"], 18 * self.GIB_KIB)

    def test_the_host_probe_books_ipgen_when_a_grown_fit_runs_ipgenerate_again(self):
        slot = self.root / "ipgen-again.lock"
        slot.touch()
        # The tool name is assembled in the child so the launch guard does not
        # see quartus_ipgenerate in this process's argv.
        holder = subprocess.Popen(
            ["flock", str(slot), sys.executable, "-c",
             "import os; os.execv('/bin/sleep', ['quartus_' + 'ipgenerate', '20'])"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while holder.pid not in qt.flock_holders(str(slot)) and time.monotonic() < deadline:
            time.sleep(0.02)
        self.assertIn(holder.pid, qt.flock_holders(str(slot)))
        path = quartus_jobs._holder_metadata_path(str(slot))
        path.write_text(json.dumps({
            "schema_version": 1, "pid": holder.pid,
            "start_time": quartus_jobs._start_time(holder.pid), "edition": "pro",
            "class": "observed-growth", "reserved_peak_gib": 18, "stage": "fit",
            "evidence": {"kind": "observed-peak-growth"},
        }))
        config = {"slots": [str(slot)],
                  "peaks": {str(slot): {"edition": "pro", "full_peak_gib": 26, "fit_peak_gib": 12}},
                  "waiters": str(self.root / "waiters"), "projects": str(self.root),
                  "pool_cap_kib": 42 * self.GIB_KIB}
        command = [sys.executable, "-c", quartus_jobs.PROBE, json.dumps(config)]
        probed = json.loads(subprocess.check_output(command, text=True))
        self.assertEqual(probed["committed_kib"], 26 * self.GIB_KIB)


def _slot_file(path: Path, text: str = "old checkout lock\n") -> Path:
    """A regular slot file as a lock taker leaves it: mode 0644, no ACL."""
    path.write_text(text)
    os.chmod(path, 0o644)
    with contextlib.suppress(OSError):
        os.removexattr(path, "system.posix_acl_access")
    return path


class _Unstatable:
    """A descriptor whose target this user cannot stat, like a privileged stdin."""

    name = "0"

    def stat(self):
        raise PermissionError(errno.EACCES, "Permission denied")


class FakeProc:
    """A /proc tree under the test's own directory.

    The installer reads it instead of the host's, so these cases do not
    depend on what else runs here: a non-dumpable quartus_sh, (sd-pam), or
    any other process of this user."""

    def __init__(self, root: Path):
        self.root = root
        root.mkdir()
        (root / "locks").write_text("")
        self.hidden: set[int] = set()
        self.privileged: set[int] = set()

    def process(self, pid: int, comm: str, argv: list[str] | None = None, *, uid: int | None = None,
                gid: int | None = None, groups=None, capabilities: int = 0, state: str = "S",
                files=(), hidden: bool = False, privileged_stdin: bool = False) -> None:
        """Add pid. ``files`` are paths it has open, on the inodes they name now."""
        uid = os.getuid() if uid is None else uid
        gid = os.getgid() if gid is None else gid
        groups = os.getgroups() if groups is None else groups
        directory = self.root / str(pid)
        (directory / "fd").mkdir(parents=True)
        (directory / "comm").write_text(f"{comm}\n")
        (directory / "cmdline").write_bytes(b"".join(f"{arg}\0".encode() for arg in
                                                     ([comm] if argv is None else argv)))
        (directory / "status").write_text(
            f"Name:\t{comm}\nState:\t{state}\n"
            f"Uid:\t{uid}\t{uid}\t{uid}\t{uid}\nGid:\t{gid}\t{gid}\t{gid}\t{gid}\n"
            f"Groups:\t{' '.join(str(group) for group in groups)}\nCapEff:\t{capabilities:016x}\n")
        for number, path in enumerate(files, start=3):
            # /proc/<pid>/fd/<n> follows the open file, not its name. A hard
            # link keeps this entry on the same inode after slot 0 moves.
            pinned = self.root / f"open-{pid}-{number}"
            os.link(path, pinned)
            (directory / "fd" / str(number)).symlink_to(pinned)
        if hidden:
            self.hidden.add(pid)
        if privileged_stdin:
            self.privileged.add(pid)

    def lock(self, pid: int, path: Path, *, kind: str = "FLOCK", waiting: bool = False) -> None:
        """Add a /proc/locks line for path's inode, as the kernel prints one."""
        info = path.stat()
        key = f"{os.major(info.st_dev):02x}:{os.minor(info.st_dev):02x}:{info.st_ino}"
        with open(self.root / "locks", "a") as stream:
            stream.write(f"1: {'-> ' if waiting else ''}{kind}  ADVISORY  WRITE {pid} {key} 0 EOF\n")

    def table(self) -> compat.ProcessTable:
        fake = self

        class Table(compat.ProcessTable):
            def descriptors(self, pid):
                # A non-dumpable process keeps /proc/<pid>/fd root-owned.
                if pid in fake.hidden:
                    raise PermissionError(errno.EACCES, "Permission denied", str(self.root / str(pid) / "fd"))
                found = super().descriptors(pid)
                return found + [_Unstatable()] if pid in fake.privileged else found

        return Table(self.root)


class CompatLinkTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.proc = FakeProc(self.root / "proc")
        self.processes = self.proc.table()

    def test_burst_slot_zero_maps_onto_slot_one_and_chip_pro_maps_onto_its_only_slot(self):
        burst = compat.compat_links(qt.LEASE_POOLS["fes-gcp-burst"], self.root)
        self.assertIn((self.root / "fes-quartus-pro-0.lock", qt.canonical_slot("pro", 1)), burst)
        self.assertIn((self.root / "fes-quartus-lite-0.lock", qt.canonical_slot("lite", 1)), burst)
        chip = dict(compat.compat_links(qt.LEASE_POOLS["chip-30x0-ai-dev"], self.root))
        self.assertEqual(chip[self.root / "fes-quartus-pro-0.lock"], "/tmp/lander-quartus-3090.lock")
        self.assertEqual(chip[self.root / "fes-quartus-lite-0.lock"], qt.canonical_slot("lite", 1))

    def test_install_replaces_an_unheld_regular_file_and_is_idempotent(self):
        link = self.root / "fes-quartus-pro-0.lock"
        link.write_text("old checkout created a private inode\n")
        target = qt.canonical_slot("pro", 1)
        self.assertIn("replace file", compat.apply_link(link, target, dry_run=True, processes=self.processes))
        self.assertFalse(link.is_symlink(), "dry-run must not replace the file")
        message = compat.apply_link(link, target, processes=self.processes)
        self.assertIn("replace file", message)
        self.assertTrue(link.is_symlink())
        self.assertEqual(os.readlink(link), target)
        self.assertIn("keep", compat.apply_link(link, target, processes=self.processes))
        snippet = compat.tmpfiles_snippet([(link, target)])
        self.assertIn(f"L {link} - - - - {target}", snippet)
        self.assertNotIn("L+", snippet)

    def test_install_retries_when_an_old_checkout_creates_slot_zero_first(self):
        link = self.root / "fes-quartus-pro-0.lock"
        target = qt.canonical_slot("pro", 1)
        original_symlink = Path.symlink_to
        created = False

        def create_then_link(path, destination, *args, **kwargs):
            nonlocal created
            if path == link and not created:
                path.write_text("old checkout won the create race\n")
                created = True
            return original_symlink(path, destination, *args, **kwargs)

        with mock.patch.object(Path, "symlink_to", create_then_link):
            message = compat.apply_link(link, target, processes=self.processes)
        self.assertTrue(created)
        self.assertIn("replace file", message)
        self.assertEqual(os.readlink(link), target)

    def assert_slot_zero_kept(self, link: Path, original) -> None:
        """Refused: slot 0 is the same regular inode, and no scratch name is left."""
        self.assertFalse(link.is_symlink())
        self.assertTrue(compat._same_inode(link.stat(), original))
        self.assertEqual(list(self.root.glob(f".{link.name}.*")), [])

    def test_install_refuses_a_held_regular_file_naming_the_proc_locks_holder(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock", "")
        original = link.stat()
        # A second open file description conflicts with the installer's as
        # another process's would. The fake /proc/locks names the holder.
        holder = open(link, "a")
        self.addCleanup(holder.close)
        fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
        self.proc.lock(4242, link)
        for dry_run in (True, False):
            with self.subTest(dry_run=dry_run), self.assertRaises(qt.QuartusLeaseError) as caught:
                compat.apply_link(link, qt.canonical_slot("pro", 1), dry_run=dry_run, processes=self.processes)
            self.assertIn("held by pid 4242", str(caught.exception))
        self.assert_slot_zero_kept(link, original)

    def test_proc_locks_lines_for_the_inode_are_read_without_descriptors(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock")
        info = link.stat()
        key = f"{os.major(info.st_dev):02x}:{os.minor(info.st_dev):02x}:{info.st_ino}"
        (self.proc.root / "locks").write_text(
            f"1: FLOCK  ADVISORY  WRITE 100 {key} 0 EOF\n"
            f"1: -> FLOCK  ADVISORY  WRITE 101 {key} 0 EOF\n"
            f"1:  -> FLOCK  ADVISORY  WRITE 102 {key} 0 EOF\n"
            f"2: POSIX  ADVISORY  WRITE 103 {key} 0 EOF\n"
            f"3: OFDLCK ADVISORY  WRITE -1 {key} 0 EOF\n"
            f"4: FLOCK  ADVISORY  WRITE 104 00:00:{info.st_ino + 1} 0 EOF\n"
            "5: POSIX  *NOINODE* WRITE 105 <none>:0 0 EOF\n")
        records = compat._lock_records(self.processes, info)
        self.assertEqual([(record.pid, record.kind, record.waiting) for record in records], [
            (100, "FLOCK", False), (101, "FLOCK", True), (102, "FLOCK", True),
            (103, "POSIX", False), (-1, "OFDLCK", False)])
        self.assertEqual(compat._flock_holders(self.processes, info), {100})

    def test_a_lock_record_on_the_old_inode_refuses_without_reading_descriptors(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock")
        original = link.stat()
        # flock(1) blocks behind the installer's lock, so /proc/locks lists it
        # as a waiter. A hidden quartus_sh with a POSIX lock on the inode has
        # it open too. Neither descriptor table is readable or needed.
        self.proc.process(4300, "flock", ["flock", str(link), "quartus_sh", "--flow", "compile"], hidden=True)
        self.proc.lock(4300, link, waiting=True)
        self.proc.process(4301, "quartus_sh", ["quartus_sh", "--flow", "compile"], hidden=True)
        self.proc.lock(4301, link, kind="POSIX")
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            compat.apply_link(link, qt.canonical_slot("pro", 1), processes=self.processes)
        self.assertIn("has its original inode open in pid 4300, 4301", str(caught.exception))
        self.assert_slot_zero_kept(link, original)

    def test_a_lock_taker_with_the_old_inode_open_is_refused(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock")
        original = link.stat()
        # An old checkout's lease waits with every slot open and no lock
        # record. Run through its #! line, comm is the script's name and
        # argv[0] the interpreter.
        self.proc.process(4400, "pc386_device_fit", ["/usr/bin/python3", "scripts/pc386_device_fit.py"],
                          files=[link], privileged_stdin=True)
        # flock(1) between its open(2) and its flock(2).
        self.proc.process(4401, "flock", ["/usr/bin/flock", str(link), "true"], files=[link])
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            compat.apply_link(link, qt.canonical_slot("pro", 1), processes=self.processes)
        self.assertIn("has its original inode open in pid 4400, 4401", str(caught.exception))
        self.assert_slot_zero_kept(link, original)

    def test_a_lock_taker_whose_descriptors_are_hidden_is_refused_by_pid(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock")
        original = link.stat()
        self.proc.process(4500, "python3", ["python3", "old-checkout.py"], hidden=True)
        # Root can open the slot here: this directory is not sticky /tmp.
        self.proc.process(4501, "python3.12", ["/usr/bin/python3.12", "-m", "service"],
                          uid=0, gid=0, groups=[], capabilities=(1 << 41) - 1, hidden=True)
        with self.assertRaises(qt.QuartusLeaseError) as caught:
            compat.apply_link(link, qt.canonical_slot("pro", 1), processes=self.processes)
        message = str(caught.exception)
        self.assertIn("cannot inspect the file descriptors of pid 4500 (python3), 4501 (python3.12)", message)
        self.assertIn("not replacing it", message)
        self.assert_slot_zero_kept(link, original)

    def test_processes_that_cannot_be_taking_the_lock_do_not_block_the_install(self):
        link = _slot_file(self.root / "fes-quartus-pro-0.lock")
        slot_one = _slot_file(self.root / "fes-quartus-pro-1.lock", "")
        # A Quartus fit is running. quartus_sh makes itself non-dumpable, so
        # its descriptor table is hidden, and it has no lock record here.
        self.proc.process(5001, "quartus_sh", ["quartus_sh", "--flow", "compile", "de25"], hidden=True)
        # Session processes of this user that hide their descriptors.
        self.proc.process(5002, "(sd-pam)", hidden=True)
        self.proc.process(5003, "ssh-agent", ["/usr/bin/ssh-agent", "-D"], hidden=True)
        self.proc.process(5004, "sshd-session", ["sshd-session: build@notty"], hidden=True)
        # Another user's Python cannot open a 0644 slot it does not own.
        self.proc.process(5005, "python3", ["/usr/bin/python3", "/usr/bin/service.py"],
                          uid=os.getuid() + 1, gid=os.getgid() + 1, groups=[], hidden=True)
        # A Python child that has exited and not been reaped: no open files.
        self.proc.process(5006, "python3", [], state="Z", hidden=True)
        # This user's lease on slot 1: a readable lock taker holding another
        # inode, with a descriptor it cannot stat.
        self.proc.process(5007, "python3", ["python3", "scripts/quartus_jobs.py"], files=[slot_one],
                          privileged_stdin=True)
        self.proc.lock(5007, slot_one)
        message = compat.apply_link(link, qt.canonical_slot("pro", 1), processes=self.processes)
        self.assertIn("replace file", message)
        self.assertEqual(os.readlink(link), qt.canonical_slot("pro", 1))

    def test_only_credentials_that_can_open_the_slot_make_a_candidate(self):
        file = SimpleNamespace(st_uid=1000, st_gid=1000, st_mode=stat.S_IFREG | 0o644)
        tmp = SimpleNamespace(st_uid=0, st_mode=stat.S_IFDIR | 0o1777)
        root = (1 << 41) - 1
        open_tmp = compat._SlotAccess.of(file, tmp, 0, False)
        self.assertTrue(open_tmp.allows(1000, {1000}, 0))
        self.assertFalse(open_tmp.allows(1001, {1001}, 0))
        self.assertTrue(open_tmp.allows(0, {0}, root))
        # fs.protected_regular: in sticky /tmp, not even root opens another
        # user's file with O_CREAT. Powerboat sets 2.
        for level in (1, 2):
            guarded = compat._SlotAccess.of(file, tmp, level, False)
            self.assertTrue(guarded.sticky_refuses)
            self.assertFalse(guarded.allows(0, {0}, root))
            self.assertTrue(guarded.allows(1000, {1000}, 0))
        rooted = SimpleNamespace(st_uid=0, st_gid=0, st_mode=stat.S_IFREG | 0o644)
        self.assertFalse(compat._SlotAccess.of(rooted, tmp, 2, False).sticky_refuses)
        group_tmp = SimpleNamespace(st_uid=0, st_mode=stat.S_IFDIR | 0o1770)
        self.assertFalse(compat._SlotAccess.of(file, group_tmp, 1, False).sticky_refuses)
        self.assertTrue(compat._SlotAccess.of(file, group_tmp, 2, False).sticky_refuses)
        shared = compat._SlotAccess.of(SimpleNamespace(st_uid=1000, st_gid=1000, st_mode=stat.S_IFREG | 0o664),
                                       None, 0, False)
        self.assertTrue(shared.allows(1001, {1001, 1000}, 0))
        self.assertFalse(shared.allows(1001, {1001}, 0))
        self.assertTrue(compat._SlotAccess.of(file, None, 0, True).allows(1001, {1001}, 0))

    def replace_on_first_try(self, path: Path, replacement: Path, flock):
        """A flock stand-in that moves ``replacement`` over ``path`` just
        before the first LOCK_EX|LOCK_NB: an open(2) that resolved the old
        inode, then lost the race to a rename."""
        replaced = []

        def replace_then_flock(descriptor, operation):
            if operation == fcntl.LOCK_EX | fcntl.LOCK_NB and not replaced:
                os.replace(replacement, path)
                replaced.append(path)
            return flock(descriptor, operation)

        return replace_then_flock, replaced

    def test_the_guard_relocks_when_slot_zero_is_replaced_between_open_and_flock(self):
        link = _slot_file(self.root / "slot.lock", "old inode\n")
        observer = open(link, "a")
        self.addCleanup(observer.close)
        flock = fcntl.flock
        replace_then_flock, replaced = self.replace_on_first_try(
            link, _slot_file(self.root / "replacement.lock", "new inode\n"), flock)
        with mock.patch.object(compat.fcntl, "flock", replace_then_flock):
            stream = compat._lock_file(link, "test slot", self.processes)
        self.addCleanup(stream.close)
        self.assertTrue(replaced)
        self.assertTrue(compat._same_inode(os.fstat(stream.fileno()), link.stat()))
        # The lock taken on the inode the path left behind was dropped.
        flock(observer, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def release_lease_stream(self, stream) -> None:
        fcntl.flock(stream, fcntl.LOCK_UN)
        with qt._descriptor_lock:
            qt._own_descriptors.discard(stream.fileno())
            stream.close()

    def test_the_lease_relocks_when_its_slot_is_replaced_between_open_and_flock(self):
        slot = _slot_file(self.root / "slot.lock", "old inode\n")
        observer = open(slot, "a")
        self.addCleanup(observer.close)
        flock = fcntl.flock
        replace_then_flock, replaced = self.replace_on_first_try(
            slot, _slot_file(self.root / "replacement.lock", "new inode\n"), flock)
        with mock.patch.object(qt, "lease_pool", return_value=(str(slot),)), \
                mock.patch.object(qt.fcntl, "flock", replace_then_flock), \
                contextlib.redirect_stderr(io.StringIO()):
            path, stream = qt._take("pro", "test", deadline=time.monotonic() + 30)
        self.addCleanup(self.release_lease_stream, stream)
        self.assertEqual(path, str(slot))
        self.assertTrue(replaced)
        self.assertTrue(compat._same_inode(os.fstat(stream.fileno()), slot.stat()))
        flock(observer, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_a_slot_replaced_again_after_the_retry_counts_as_busy_and_holds_nothing(self):
        slot = _slot_file(self.root / "slot.lock", "first\n")
        second = _slot_file(self.root / "second.lock", "second\n")
        third = _slot_file(self.root / "third.lock", "third\n")
        observers = [open(path, "a") for path in (slot, second)]
        for observer in observers:
            self.addCleanup(observer.close)
        flock = fcntl.flock
        moves = [second, third]

        def replace_every_time(descriptor, operation):
            if operation == fcntl.LOCK_EX | fcntl.LOCK_NB and moves:
                os.replace(moves.pop(0), slot)
            return flock(descriptor, operation)

        with qt._descriptor_lock:
            opened = [open(slot, "a")]
            qt._own_descriptors.add(opened[0].fileno())
        with mock.patch.object(qt.fcntl, "flock", replace_every_time):
            locked = qt._lock_slot(opened, 0, str(slot))
        self.addCleanup(self.release_lease_stream, opened[0])
        self.assertFalse(locked)
        self.assertEqual(moves, [])
        self.assertTrue(compat._same_inode(os.fstat(opened[0].fileno()), slot.stat()))
        # Neither inode the path left behind is still locked, and the
        # descriptor for the current one is ready for the next round.
        for observer in observers:
            flock(observer, fcntl.LOCK_EX | fcntl.LOCK_NB)
        flock(opened[0], fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_cli_dry_run_prints_the_burst_links_and_writes_nothing(self):
        pool = qt.QuartusPool(slots=qt.LEASE_POOLS["fes-gcp-burst"], peaks=dict(qt.PEAK_RSS_GIB),
                              hostname="fes-gcp-burst", source="test")
        stdout = io.StringIO()
        with mock.patch.object(qt, "resolve_pool", return_value=pool), contextlib.redirect_stdout(stdout):
            code = compat.main(["install", "--dry-run", "--link-dir", str(self.root),
                                "--write-tmpfiles", str(self.root / "tmpfiles.conf")], processes=self.processes)
        self.assertEqual(code, 0)
        self.assertIn("would write", stdout.getvalue())
        self.assertFalse((self.root / "fes-quartus-pro-0.lock").exists())
        self.assertFalse((self.root / "tmpfiles.conf").exists())
        with mock.patch.object(qt, "resolve_pool", return_value=pool), contextlib.redirect_stdout(io.StringIO()):
            code = compat.main(["install", "--link-dir", str(self.root)], processes=self.processes)
        self.assertEqual(code, 0)
        self.assertEqual(os.readlink(self.root / "fes-quartus-pro-0.lock"), qt.canonical_slot("pro", 1))
        self.assertEqual(os.readlink(self.root / "fes-quartus-lite-0.lock"), qt.canonical_slot("lite", 1))


class CompatLinkIntegrationTest(unittest.TestCase):
    """INTEGRATION TEST: the one installer case on the kernel's own /proc.

    Every other installer case hands it a FakeProc. This one needs the
    kernel to show a real descriptor and a real lock, so it runs an old
    checkout's open-then-flock in a child and gives the installer a process
    table that lists that child alone. Nothing else running on the host is
    read (a busy build host has hidden quartus_sh, (sd-pam), ...).
    /proc/locks is one table for the host, but only lines for this test's
    own inode count."""

    def wait_for(self, marker: Path, message: str) -> None:
        deadline = time.monotonic() + 10
        while not marker.exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        self.assertTrue(marker.exists(), message)

    def test_install_refuses_a_spawned_old_checkout_before_and_after_its_flock(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        link = _slot_file(root / "fes-quartus-pro-0.lock")
        original = link.stat()
        opened, release, locked, done = (root / name for name in ("opened", "release", "locked", "done"))
        child_script = root / "old-checkout.py"
        child_script.write_text(
            "import fcntl, os, sys, time\n"
            "from pathlib import Path\n"
            "deadline = time.monotonic() + 60\n"
            "def wait(marker):\n"
            "    while not Path(marker).exists() and time.monotonic() < deadline: time.sleep(0.01)\n"
            "fd = os.open(sys.argv[1], os.O_RDWR | os.O_APPEND)\n"
            "Path(sys.argv[2]).touch()\n"
            "wait(sys.argv[3])\n"
            "fcntl.flock(fd, fcntl.LOCK_EX)\n"
            "Path(sys.argv[4]).touch()\n"
            "wait(sys.argv[5])\n"
        )
        # The installer knows an old checkout by its interpreter's name.
        self.assertRegex(Path(sys.executable).name, compat._LOCK_TAKER)
        child = subprocess.Popen([sys.executable, str(child_script), str(link),
                                  str(opened), str(release), str(locked), str(done)])

        class OnlyTheChild(compat.ProcessTable):
            def pids(self):
                return [child.pid]

        target = qt.canonical_slot("pro", 1)
        try:
            self.wait_for(opened, "the old checkout did not open slot 0")
            # Open, not locked: no /proc/locks line. Its descriptors show it.
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                compat.apply_link(link, target, processes=OnlyTheChild())
            self.assertIn(f"has its original inode open in pid {child.pid}", str(caught.exception))
            self.assertFalse(link.is_symlink())
            self.assertTrue(compat._same_inode(link.stat(), original))

            release.touch()
            self.wait_for(locked, "the old checkout could not lock the restored slot inode")
            self.assertIn(child.pid, qt.flock_holders(str(link)))
            # Locked: refused from /proc/locks before anything moves.
            with self.assertRaises(qt.QuartusLeaseError) as caught:
                compat.apply_link(link, target, processes=OnlyTheChild())
            self.assertIn(f"held by pid {child.pid}", str(caught.exception))
            self.assertTrue(compat._same_inode(link.stat(), original))
        finally:
            release.touch()
            done.touch()
            try:
                child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait(timeout=5)


if __name__ == "__main__":
    unittest.main()
