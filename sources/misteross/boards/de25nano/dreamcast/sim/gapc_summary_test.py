import csv
import io
import unittest

from gapc_summary import STARTS, summarize


NAMES = ["retire", "operand_read_axi_first", *[f"test{i}" for i in range(30)]]
HEADER = ["mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped"]
HEADER += [f"b{band}_{name}" for band in STARTS for name in NAMES]


def capture(*changes):
    out = io.StringIO()
    writer = csv.DictWriter(out, HEADER)
    writer.writeheader()
    for i, patch in enumerate(changes, 1):
        row = dict.fromkeys(HEADER, 0)
        row.update(lease=i, mailbox_epoch=7, done_request=0xffffffff, next_request=0,
                   holly_ticks=18_500_000, b0_operand_read_axi_first=15_000_000,
                   b75_retire=15_000_000, b150_retire=7_000_000)
        row.update(patch)
        writer.writerow(row)
    out.seek(0)
    return out


class GapcSummaryTest(unittest.TestCase):
    def test_epoch_and_exact_bands(self):
        report = summarize(capture({}, {"mailbox_epoch": 8, "dropped": 1}))["mailbox_epochs"]
        self.assertEqual(set(report), {7, 8})
        self.assertEqual(report[7]["median_writer_to_start_ms"], 185)
        self.assertEqual(report[8]["transport_drops_observed"], 1)
        bands = report[7]["bands_by_start_ms"]
        self.assertEqual([bands[n]["median_duration_ms"] for n in STARTS], [75, 75, 35])
        self.assertEqual(bands[0]["buckets"], [
            {"name": "operand_read_axi_first", "median_ms": 75, "pooled_fraction": 1},
        ])

    def test_unchanged_total_but_wrong_band_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "band 0 ms"):
            summarize(capture({"b0_operand_read_axi_first": 14_999_999, "b75_retire": 15_000_001}))

    def test_wrong_join_or_repeated_lease(self):
        with self.assertRaisesRegex(ValueError, "bad GPJ1 interval"):
            summarize(capture({"next_request": 1}))
        with self.assertRaisesRegex(ValueError, "bad GPJ1 interval"):
            summarize(capture({}, {"lease": 1}))
