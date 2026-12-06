import unittest

from scripts.ramtest_board_timing import EXPECTED_PATHS, GROUPS, covered, read_binding, tester_binding


class ReadBindingTest(unittest.TestCase):
    def test_tester_takes_the_word_two_capture_edges_after_its_launch(self):
        # CL2 word launched at chip edge 2.5, pad sample 14.167 ns later
        # (39.167 ns after the READ edge): capture edges at 29.167 and 39.167.
        self.assertEqual(tester_binding(), 2)

    def test_one_clock_earlier_is_one_edge_earlier(self):
        self.assertEqual(read_binding(10000, 4167), 1)

    def test_a_sample_on_a_whole_clock_takes_that_edge(self):
        self.assertEqual(read_binding(10000, 20000), 2)
        self.assertEqual(read_binding(20000, 19167), 1)


class CoverageTest(unittest.TestCase):
    def result(self, paths=None, unconstrained=()):
        rows = {("c", g, k): {"paths": EXPECTED_PATHS[g] if paths is None else paths,
                              "slack_ns": 1.0 if paths != 0 else None}
                for g in GROUPS for k in ("setup", "hold")}
        return {"corners": ["c"], "rows": rows, "unconstrained_sdram": list(unconstrained)}

    def test_every_group_timed(self):
        self.assertTrue(covered(self.result()))

    def test_a_group_without_paths_fails_coverage(self):
        self.assertFalse(covered(self.result(paths=0)))

    def test_a_group_missing_or_gaining_one_path_fails_coverage(self):
        for group in GROUPS:
            for kind in ("setup", "hold"):
                for delta in (-1, 1):
                    with self.subTest(group=group, kind=kind, delta=delta):
                        result = self.result()
                        result["rows"][("c", group, kind)]["paths"] += delta
                        self.assertFalse(covered(result))

    def test_an_unconstrained_sdram_port_fails_coverage(self):
        self.assertFalse(covered(self.result(unconstrained=["SDRAM_A[0]"])))


if __name__ == "__main__":
    unittest.main()
