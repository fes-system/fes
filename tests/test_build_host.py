"""The rented build host's pool file (scripts/build-host/quartus-pool.toml)."""
from pathlib import Path
import tomllib
import unittest

POOL = Path(__file__).resolve().parents[1] / "scripts/build-host/quartus-pool.toml"


class PoolFile(unittest.TestCase):
    def test_every_pro_slot_fits_at_the_dreamcast_peak(self):
        pool = tomllib.loads(POOL.read_text(encoding="utf-8"))
        peak = pool["peak_rss_gib"]["pro"]
        self.assertGreaterEqual(peak, 26)
        self.assertEqual(peak, pool["pro"]["ipgen_peak_gib"])
        self.assertLessEqual(pool["slots"]["pro"] * peak, pool["ram_gib"])


if __name__ == "__main__":
    unittest.main()
