"""The burst VM's monthly hour limit (scripts/gcp-burst/burst_hours.py)."""
from datetime import datetime, timezone
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve()
SOURCE = next(p for p in (HERE.parents[1] / "scripts/gcp-burst/burst_hours.py",
                          HERE.with_name("burst_hours.py")) if p.exists())
spec = importlib.util.spec_from_file_location("burst_hours", SOURCE)
bh = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bh)


def at(*parts):
    return datetime(*parts, tzinfo=timezone.utc).timestamp()


class Hours(unittest.TestCase):
    def test_counts_machine_time_across_ticks_and_boots(self):
        t = at(2027, 1, 5, 10)
        s = bh.account({}, t, 600, "a")
        s = bh.account(s, t + 300, 900, "a")
        self.assertAlmostEqual(s["hours"], 0.25, places=3)
        s = bh.account(s, t + 90000, 600, "b")  # off for a day, then ten minutes on
        self.assertAlmostEqual(s["hours"], 0.25 + 1 / 6, places=3)

    def test_late_timer_still_counts_the_whole_gap(self):
        t = at(2027, 1, 5, 10)
        s = bh.account({}, t, 0, "a")
        self.assertAlmostEqual(bh.account(s, t + 7200, 7200, "a")["hours"], 2, places=3)

    def test_shutdown_count_keeps_the_time_after_the_last_tick(self):
        with tempfile.TemporaryDirectory() as home:
            state = Path(home, "state.json")
            boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
            now = at(2027, 1, 5, 10)
            bh.save(state, {"month": "2027-01", "hours": 1.0, "limit": 60.0, "last": now, "boot": boot, "idle_ticks": 1})
            with mock.patch.object(bh, "VM_STATE", state), mock.patch.object(bh.time, "time", return_value=now + 240):
                self.assertEqual(bh.main(["count"]), 0)
            kept = bh.load(state)
            self.assertAlmostEqual(kept["hours"], 1 + 240 / 3600, places=3)
            self.assertEqual(kept["idle_ticks"], 1)
            # The next boot adds only its own time.
            s = bh.account(kept, now + 90000, 60, "next")
            self.assertAlmostEqual(s["hours"], 1 + 300 / 3600, places=3)

    def test_new_month_starts_from_its_first_minute(self):
        s = {"month": "2026-12", "hours": 75.0, "limit": 60.0, "last": at(2026, 12, 31, 23, 58), "boot": "a"}
        s = bh.account(s, at(2027, 1, 1, 0, 3), 9e5, "a")
        self.assertEqual(s["month"], "2027-01")
        self.assertAlmostEqual(s["hours"], 0.05, places=3)
        self.assertEqual(s["limit"], 60.0)

    def test_limit_waits_for_builds_then_stops(self):
        s = {"hours": 59.9, "limit": 60.0}
        self.assertFalse(bh.decide(s, False)[0])
        s = {"hours": 60.1, "limit": 60.0}
        off, s = bh.decide(s, True)
        self.assertFalse(off)
        off, s = bh.decide(s, False)
        self.assertFalse(off)
        self.assertTrue(bh.decide(s, False)[0])
        self.assertTrue(bh.decide({"hours": 62.0, "limit": 60.0}, True)[0])

    def test_watch_moves_caller_config_aside_and_back(self):
        with tempfile.TemporaryDirectory() as home:
            config = Path(home, bh.CONFIG)
            config.parent.mkdir(parents=True)
            config.write_text("x")
            state = Path(home, "state")
            with mock.patch.dict(bh.os.environ, HOME=home), mock.patch.object(bh, "WATCH_DIR", state), \
                    mock.patch.object(bh, "CALLERS", ("local",)), mock.patch.object(bh, "SSH", ("false",)):
                bh.save(state / "last-seen.json", {"month": bh.month(bh.time.time()), "hours": 61, "limit": 60})
                self.assertEqual(bh.watch(), 0)
                self.assertFalse(config.exists())
                self.assertEqual(bh.watch(), 0)
                self.assertEqual(Path(home, bh.ASIDE).read_text(), "x")
                bh.save(state / "last-seen.json", {"month": "2000-01", "hours": 61, "limit": 60})
                self.assertEqual(bh.watch(), 0)
                self.assertEqual(config.read_text(), "x")


if __name__ == "__main__":
    unittest.main()
