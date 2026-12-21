"""Ensure native lifecycle phases neither drop nor repeat existing Go tests."""
import ast
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
TAMAGO = ROOT / "platform/embedded/fesos"
# Read the runner's literal policy without importing build tooling into the
# shared parent-test interpreter or changing its module search path.
tree = ast.parse((TAMAGO / "nativefabric/verify.py").read_text())
PHASES = next(ast.literal_eval(node.value) for node in tree.body
              if isinstance(node, ast.Assign)
              and any(isinstance(target, ast.Name) and target.id == "NATIVE_PHASES" for target in node.targets))


class NativePhaseTests(unittest.TestCase):
    def test_existing_native_cases_belong_to_exactly_one_phase(self):
        directories = ("usbcontrol", "dwc2", "board/arm64map", "nativefabric",
                       "nativefabriccheck", "embeddedcontrol", "fabricmodel", "runtimeadmission")
        cases = []
        for directory in directories:
            for source in (TAMAGO / directory).rglob("*_test.go"):
                for name in re.findall(r"^func (Test\w+)\(t \*testing\.T\)", source.read_text(), re.MULTILINE):
                    cases.append((source, name))
        self.assertGreater(len(cases), 100)
        selected = {label: 0 for label, _ in PHASES}
        for source, name in cases:
            phases = []
            for label, (flag, pattern) in PHASES:
                self.assertIn(flag, ("-run", "-skip"))
                match = re.search(pattern, name) is not None
                if match == (flag == "-run"):
                    phases.append(label)
                    selected[label] += 1
            self.assertEqual(len(phases), 1, (str(source.relative_to(ROOT)), name, phases))
        self.assertTrue(all(selected.values()), selected)

    def test_phase_labels_are_unique_and_keep_90s_timeout(self):
        labels = [label for label, _ in PHASES]
        self.assertTrue(all(isinstance(label, str) and label for label in labels))
        self.assertEqual(len(labels), len(set(labels)))
        source = (TAMAGO / "nativefabric/verify.py").read_text()
        timeouts = re.findall(r'"-timeout",\s*"([^"]+)"', source)
        self.assertGreater(len(timeouts), 0)
        self.assertEqual(set(timeouts), {"90s"}, timeouts)

    def test_phase_patterns_form_prefix_free_exhaustive_partition(self):
        def branches(pattern):
            match = re.fullmatch(r"\^Test(?:\(([^)]+)\)|([A-Za-z0-9_]+))", pattern)
            self.assertIsNotNone(match, pattern)
            return match.group(1).split("|") if match.group(1) else [match.group(2)]

        skip_phases = [(label, pat) for label, (flag, pat) in PHASES if flag == "-skip"]
        run_phases = [(label, pat) for label, (flag, pat) in PHASES if flag == "-run"]
        self.assertEqual([label for label, _ in skip_phases], ["native-tests"])
        self.assertGreater(len(run_phases), 0)

        run_branches = []
        for label, pat in run_phases:
            for branch in branches(pat):
                run_branches.append((branch, label))

        for i, (a, label_a) in enumerate(run_branches):
            for j, (b, label_b) in enumerate(run_branches):
                if i != j:
                    self.assertFalse(
                        a.startswith(b) or b.startswith(a),
                        f"prefix collision between {a!r} ({label_a}) and {b!r} ({label_b})",
                    )

        skip_branches = branches(skip_phases[0][1])
        self.assertEqual(len(skip_branches), len(set(skip_branches)))
        self.assertEqual(
            set(skip_branches),
            {branch for branch, _ in run_branches},
        )


if __name__ == "__main__":
    unittest.main()
