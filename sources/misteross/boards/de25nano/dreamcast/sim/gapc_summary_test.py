import csv
import io
import unittest

from gapc_summary import ACTIVITY, PC_COUNTS, PC_FIELDS, STARTS, TIMING, summarize


NAMES = ["retire", "operand_read_axi_first", "fpu_wait", "other_cpu", *[f"test{i}" for i in range(28)]]
HEADER = ["mailbox_epoch", "lease", "done_request", "next_request", "holly_ticks", "dropped"]
HEADER += [f"b{band}_{name}" for band in STARTS for name in NAMES]
DETAIL = ["fp_fsrra", "core_other", "core_data_wait_internal",
          *[f"fp_test{i}" for i in range(15)], *[f"core_test{i}" for i in range(14)]]
DETAIL_HEADER = [f"sh4_b{band}_{name}" for band in STARTS for name in DETAIL]
WAIT_HEADER = [f"sh4_b{band}_wait_{phase}" for band in STARTS for phase in ("cache_return", "refill_handoff", "request_setup")]


def capture(*changes, detail=False, wait=False, activity=False, pcs=False, routines=False, timing=False, omit=None):
    out = io.StringIO()
    header = HEADER + DETAIL_HEADER if detail else HEADER
    if wait:
        header += WAIT_HEADER
    if activity:
        header += [f"sh4_b{band}_{name}" for band in STARTS for name in ACTIVITY]
    if routines:
        header += [f"sh4_b{band}_{name}" for band in STARTS for name in PC_COUNTS]
    if timing:
        header += [f"events_{i}" for i in range(8)] + list(TIMING)
    if pcs:
        header += ["sequence", "late_pc_count", *PC_FIELDS]
    header = [name for name in header if name != omit]
    writer = csv.DictWriter(out, header)
    writer.writeheader()
    for i, patch in enumerate(changes, 1):
        row = dict.fromkeys(header, 0)
        row.update(lease=i, mailbox_epoch=7, done_request=0xffffffff, next_request=0,
                   holly_ticks=18_500_000, b0_operand_read_axi_first=15_000_000,
                   b75_retire=15_000_000, b150_retire=7_000_000)
        row.update(patch)
        if activity:
            for band in STARTS:
                key = f"sh4_b{band}_retire_outside"
                if key in header and key not in patch:
                    row[key] = row[f"b{band}_retire"] - row.get(f"sh4_b{band}_retire_callback", 0)
                other = f"sh4_b{band}_pc_other"
                if other in header and other not in patch:
                    row[other] = row[key] - sum(row.get(f"sh4_b{band}_{name}", 0)
                                               for name in PC_COUNTS[:-1] if name.startswith("pc_"))
        writer.writerow(row)
    out.seek(0)
    return out


class GapcSummaryTest(unittest.TestCase):
    def test_last_vblank_and_interrupt_order(self):
        opts = dict(detail=True, wait=True, activity=True, routines=True, timing=True)
        event = dict(events_0=11, events_2=11, events_4=12, events_5=10, events_6=1,
                     vblank_in_last_slot=36_800_001, vblank_in_irq_slot=36_820_001,
                     vblank_in_shared_irq_slot=100, vblank_in_w1c_slot=36_850_001,
                     vblank_in_retire_outside=199_990, vblank_in_retire_callback=10,
                     sh4_b150_retire_callback=10)
        before = dict(events_4=1, events_5=1, vblank_in_irq_slot=1)
        shared = dict(event, vblank_in_shared_irq_slot=36_810_000)
        stale = dict(event, vblank_in_w1c_slot=35_000_001)
        report = summarize(capture(event, before, shared, stale, **opts))["mailbox_epochs"][7]["vblank_in"]
        self.assertEqual(report["classification"], dict(ordered=1, no_assertion=1, shared_irq=1, incomplete_order=1))
        self.assertEqual(report["medians"], dict(earlier_assertions=10, done_to_last_assertion_ms=184,
                         last_assertion_to_start_ms=1, assertion_to_irq_ms=0.1, irq_to_w1c_ms=0.15,
                         irq_to_start_ms=0.9, w1c_to_start_ms=0.75,
                         retire_callback_since_last_assertion=10, retire_outside_since_last_assertion=199_990))
        for bad in [dict(events_0=0), dict(vblank_in_last_slot=2), dict(vblank_in_irq_slot=37_000_001),
                    dict(vblank_in_w1c_slot=4), dict(vblank_in_last_slot=1),
                    dict(vblank_in_shared_irq_slot=36_820_001), dict(vblank_in_retire_callback=-1),
                    dict(vblank_in_retire_outside=200_000), dict(events_4=10)]:
            with self.assertRaisesRegex(ValueError, "VBlank"):
                summarize(capture(dict(event, **bad), **opts))
        for omit in ("events_0", TIMING[-1]):
            with self.assertRaisesRegex(ValueError, "VBlank"):
                summarize(capture({}, omit=omit, **opts))

    def test_pc_counts_are_per_band_and_entry_is_a_subset(self):
        opts = dict(detail=True, wait=True, activity=True, routines=True)
        first = dict(sh4_b75_pc_8c141b96=5, sh4_b75_entry_8c141b96=2, sh4_b150_retire_callback=100)
        last = dict(holly_ticks=22_000_000, b150_retire=14_000_000, sh4_b75_pc_8c141b96=7,
                    sh4_b150_pc_8c141b96=11, sh4_b150_entry_8c141b96=1, sh4_b150_pc_8c126df4=3)
        report = summarize(capture(first, last, **opts))["mailbox_epochs"][7]
        delta = report["activity_by_gap_duration"]["long_minus_near_mean_counts"]
        bands = report["activity_by_gap_duration_and_band_ms"]
        self.assertEqual((delta["pc_8c141b96"], delta["entry_8c141b96"], delta["pc_other"]), (13, -1, 7_000_084))
        self.assertEqual(bands[150]["long_minus_near_mean_counts"]["pc_8c141b96"], 11)
        for k, value in delta.items():
            self.assertEqual(sum(bands[b]["long_minus_near_mean_counts"][k] for b in STARTS), value)
        with self.assertRaisesRegex(ValueError, "header"):
            summarize(capture({}, omit="sh4_b75_entry_8c141b96", **opts))
        with self.assertRaisesRegex(ValueError, "mixed"):
            summarize(capture({}, pcs=True, **opts))
        for bad in (dict(sh4_b150_pc_other=23), dict(sh4_b75_entry_8c141b96=6)):
            with self.assertRaisesRegex(ValueError, "outside PC split"):
                summarize(capture({**first, **bad}, **opts))

    def test_outside_pc_sample_validation_and_coverage(self):
        opts = dict(detail=True, wait=True, activity=True, pcs=True)
        first = dict(sequence=8010, sh4_b150_retire_callback=7_000_000-8464,
                     late_pc_count=2, late_pc_0=0x8c12bf52, late_pc_1=0)
        last = dict(sequence=0, holly_ticks=22_000_000, b150_retire=14_000_000,
                    late_pc_count=256, **dict.fromkeys(PC_FIELDS, 0x8c010020))
        result = summarize(capture(first, last, **opts))["mailbox_epochs"][7]["outside_pc_after_150_ms"]
        self.assertEqual(result["all"]["outside_retired"], 8464)
        self.assertEqual(result["all"]["truncated_windows_excluded"], 1)
        self.assertEqual(result["180_to_under_190_ms"]["page_samples_4k"], {"8c12b000": 1, "00000000": 1})
        self.assertEqual(result["at_least_220_ms"]["sample_count"], 0)
        for bad in (dict(late_pc_count=1), dict(late_pc_2=2), dict(late_pc_0=1),
                    dict(late_pc_1=0x8c12cb98), dict(sh4_b150_retire_callback=7_000_000-8463)):
            with self.assertRaisesRegex(ValueError, "PC"):
                summarize(capture({**first, **bad}, **opts))
        with self.assertRaisesRegex(ValueError, "PC header"):
            summarize(capture(first, omit="late_pc_255", **opts))

    def test_retirement_difference_and_fills_across_boundaries(self):
        first = {"sh4_b75_retire_callback": 20, "sh4_b75_callback_entries": 1,
                 "sh4_b0_ifill_completed": 1, "sh4_b75_ifill_started": 1, "sh4_b150_ifill_cancelled": 1}
        last = {"holly_ticks": 22_000_000, "b150_retire": 14_000_000,
                "sh4_b150_retire_callback": 100, "sh4_b150_ifill_started": 1}
        result = summarize(capture(first, last, detail=True, wait=True, activity=True))["mailbox_epochs"][7]
        diff = result["activity_by_gap_duration"]["long_minus_near_mean_counts"]
        self.assertEqual((diff["retired"], diff["retire_callback"], diff["retire_outside"]),
                         (7_000_000, 80, 6_999_920))
        self.assertEqual(result["activity_whole_gap"]["pooled_cancelled_fraction_of_outcomes"], 0.5)
        self.assertIsNone(result["bands_by_start_ms"][0]["activity"]["pooled_callback_fraction"])
        self.assertNotIn("activity_whole_gap", summarize(capture({}, detail=True, wait=True))["mailbox_epochs"][7])

    def test_missing_and_impossible_activity(self):
        config = dict(detail=True, wait=True, activity=True)
        with self.assertRaisesRegex(ValueError, "detail header"):
            summarize(capture({}, omit="sh4_b75_ifill_started", **config))
        for bad in ({"sh4_b75_retire_outside": 0}, {"sh4_b0_callback_entries": 1}):
            with self.assertRaisesRegex(ValueError, "retire split"):
                summarize(capture(bad, **config))
        with self.assertRaisesRegex(ValueError, "impossible I-cache"):
            summarize(capture({"sh4_b0_ifill_started": 1, "sh4_b75_ifill_cancelled": 2}, **config))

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

    def test_internal_wait_closes_in_each_band(self):
        shares = dict(b0_operand_read_axi_first=13_000_000, b0_other_cpu=2_000_000,
                      sh4_b0_core_data_wait_internal=2_000_000,
                      sh4_b0_wait_cache_return=600_000, sh4_b0_wait_refill_handoff=1_000_000,
                      sh4_b0_wait_request_setup=400_000, b150_retire=6_800_000, b150_other_cpu=200_000,
                      sh4_b150_core_data_wait_internal=200_000, sh4_b150_wait_cache_return=200_000)
        report = summarize(capture(shares, detail=True, wait=True))["mailbox_epochs"][7]
        whole = report["sh4_detail_whole_gap"]["core_data_wait_internal"]
        self.assertEqual(whole["median_ms"], 11)
        self.assertEqual([(b["name"], b["median_ms"]) for b in whole["buckets"]],
                         [("wait_refill_handoff", 5), ("wait_cache_return", 4), ("wait_request_setup", 2)])
        self.assertEqual(report["bands_by_start_ms"][150]["sh4_detail"]["core_data_wait_internal"]["median_ms"], 1)
        self.assertNotIn("core_data_wait_internal", summarize(capture({}, detail=True))["mailbox_epochs"][7]["sh4_detail_whole_gap"])
        # Moving one real slot preserves the overall sum but breaks both parent bands.
        with self.assertRaisesRegex(ValueError, "core_data_wait_internal split mismatch.*band 0"):
            summarize(capture({**shares, "sh4_b0_wait_cache_return":599_999, "sh4_b75_wait_cache_return":1},
                              detail=True, wait=True))
        with self.assertRaisesRegex(ValueError, "detail header"):
            summarize(capture({}, detail=True, wait=True, omit="sh4_b150_wait_refill_handoff"))
