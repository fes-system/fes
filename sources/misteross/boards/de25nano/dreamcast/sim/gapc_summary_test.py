import csv
import io
import unittest

from gapc_summary import STARTS, summarize


NAMES = ["retire", "operand_read_axi_first", "fpu_wait", "other_cpu", *[f"test{i}" for i in range(28)]]
HEADER = ["mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped"]
HEADER += [f"b{band}_{name}" for band in STARTS for name in NAMES]
DETAIL = ["fp_fsrra", "core_other", *[f"{g}_test{i}" for g in ("fp", "core") for i in range(15)]]
DETAIL_HEADER = [f"sh4_b{band}_{name}" for band in STARTS for name in DETAIL]


def capture(*changes, detail=False, omit=None):
    out = io.StringIO()
    header = HEADER + DETAIL_HEADER if detail else HEADER
    header = [name for name in header if name != omit]
    writer = csv.DictWriter(out, header)
    writer.writeheader()
    for i, patch in enumerate(changes, 1):
        row = dict.fromkeys(header, 0)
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

    def test_exact_fsrra_whole_gap_and_bands(self):
        shares = dict(b0_operand_read_axi_first=14_200_000, b0_fpu_wait=800_000,
                      sh4_b0_fp_fsrra=600_000, sh4_b0_fp_test0=200_000,
                      b75_retire=14_000_000, b75_other_cpu=1_000_000, sh4_b75_core_other=1_000_000,
                      b150_retire=6_800_000, b150_fpu_wait=200_000, sh4_b150_fp_fsrra=200_000)
        result = summarize(capture(shares, detail=True))["mailbox_epochs"][7]
        whole = result["sh4_detail_whole_gap"]
        self.assertEqual(whole["fpu_wait"]["median_ms"], 5)
        self.assertEqual(whole["fpu_wait"]["buckets"][0],
                         {"name": "fp_fsrra", "median_ms": 4, "pooled_fraction_of_parent": 0.8})
        self.assertEqual(whole["other_cpu"]["buckets"][0]["median_ms"], 5)
        self.assertEqual(result["bands_by_start_ms"][0]["sh4_detail"]["fpu_wait"]["buckets"][0]["median_ms"], 3)

    def test_partial_detail_and_wrong_parent_are_rejected(self):
        with self.assertRaisesRegex(ValueError, "detail header"):
            summarize(capture({}, detail=True, omit="sh4_b150_fp_fsrra"))
        with self.assertRaisesRegex(ValueError, "other_cpu split mismatch"):
            summarize(capture({"sh4_b75_core_other": 1}, detail=True))
