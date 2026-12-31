"""Ensure native lifecycle phases neither drop nor repeat existing Go tests."""
import ast
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
TAMAGO = ROOT / "platform/embedded/fesos"
DE25RUNTIME = ROOT / "platform/de25runtime"
# Read the runner's literal policy without importing build tooling into the
# shared parent-test interpreter or changing its module search path.
VERIFY_SOURCE = (TAMAGO / "nativefabric/verify.py").read_text()
tree = ast.parse(VERIFY_SOURCE)


def _literal_binding(name):
    return next(
        ast.literal_eval(node.value)
        for node in tree.body
        if isinstance(node, ast.Assign)
        and any(isinstance(target, ast.Name) and target.id == name for target in node.targets)
    )


SUPPORT_PACKAGES = _literal_binding("NATIVE_SUPPORT_PACKAGES")
DE25RUNTIME_SUPPORT_PACKAGES = _literal_binding("DE25RUNTIME_SUPPORT_PACKAGES")
PHASES = _literal_binding("NATIVE_PHASES")


def matches_phase(args, name):
    if len(args) < 2 or len(args) % 2 != 0:
        raise AssertionError(f"phase args must be flag/pattern pairs: {args!r}")
    for i in range(0, len(args), 2):
        flag, pattern = args[i], args[i + 1]
        if flag not in ("-run", "-skip"):
            raise AssertionError(f"unsupported phase flag: {flag!r}")
        matched = re.search(pattern, name) is not None
        if flag == "-run" and not matched:
            return False
        if flag == "-skip" and matched:
            return False
    return True


class NativePhaseTests(unittest.TestCase):
    def test_support_packages_cover_non_nativefabric_packages(self):
        expected = (
            "./usbcontrol",
            "./dwc2",
            "./board/arm64map",
            "./nativefabriccheck",
            "./embeddedcontrol/...",
        )
        self.assertEqual(SUPPORT_PACKAGES, expected)
        for pkg in SUPPORT_PACKAGES:
            directory = TAMAGO / pkg.removeprefix("./").removesuffix("/...")
            tests = [
                name
                for source in directory.rglob("*_test.go")
                for name in re.findall(r"^func (Test\w+)\(t \*testing\.T\)", source.read_text(), re.MULTILINE)
            ]
            self.assertTrue(tests, pkg)
        expected_de25 = (
            "./fabricmodel",
            "./runtimeadmission",
        )
        self.assertEqual(DE25RUNTIME_SUPPORT_PACKAGES, expected_de25)
        for pkg in DE25RUNTIME_SUPPORT_PACKAGES:
            directory = DE25RUNTIME / pkg.removeprefix("./").removesuffix("/...")
            tests = [
                name
                for source in directory.rglob("*_test.go")
                for name in re.findall(r"^func (Test\w+)\(t \*testing\.T\)", source.read_text(), re.MULTILINE)
            ]
            self.assertTrue(tests, pkg)

    def test_existing_native_cases_belong_to_exactly_one_phase(self):
        labels = [label for label, _ in PHASES]
        self.assertEqual(len(labels), len(set(labels)))
        self.assertNotIn("native-support-tests", labels)
        cases = []
        for source in sorted((TAMAGO / "nativefabric").rglob("*_test.go")):
            for name in re.findall(r"^func (Test\w+)\(t \*testing\.T\)", source.read_text(), re.MULTILINE):
                cases.append((source, name))
        self.assertGreater(len(cases), 100)
        selected = {label: 0 for label in labels}
        for source, name in cases:
            phases = []
            for label, args in PHASES:
                if matches_phase(args, name):
                    phases.append(label)
                    selected[label] += 1
            self.assertEqual(len(phases), 1, (str(source.relative_to(ROOT)), name, phases))
        self.assertTrue(all(selected.values()), selected)

    def test_future_family_names_belong_to_exactly_one_phase(self):
        future_names = (
            "TestFutureUnclassifiedFeature",
            "TestLibraryFutureCase",
            "TestDE25FutureCase",
            "TestDevFutureCase",
            "TestMenuFutureCase",
            "TestSelectedMenuFutureCase",
            "TestProgramFutureCase",
            "TestOwnedInstallFutureCase",
            "TestInstalledProgramFutureCase",
            "TestFullTenfootFutureCase",
            "TestSharedFutureCase",
            "TestSpectrumFutureCase",
            "TestStagedFutureCase",
            "TestStagingFutureCase",
            "TestHTTPStagedFutureCase",
            "TestROMFutureCase",
            "TestTenfootFutureCase",
            "TestNativeFutureCase",
            "TestControllableFutureCase",
            "TestRetainedFutureCase",
            "TestEndToEndFutureCase",
            "TestFESData3FutureCase",
            "TestBackendFutureCase",
        )
        for name in future_names:
            matched = [label for label, args in PHASES if matches_phase(args, name)]
            self.assertEqual(len(matched), 1, (name, matched))

    def test_verify_retains_90s_timeout_and_re2_patterns(self):
        for label, args in PHASES:
            for i in range(0, len(args), 2):
                pattern = args[i + 1]
                for forbidden in ("(?=", "(?!", "(?<=", "(?<!"):
                    self.assertNotIn(forbidden, pattern, (label, pattern))
        timeouts = []
        for node in ast.walk(tree):
            if isinstance(node, ast.List):
                items = [
                    elt.value if isinstance(elt, ast.Constant) and isinstance(elt.value, str) else None
                    for elt in node.elts
                ]
                for idx, val in enumerate(items[:-1]):
                    if val == "-timeout":
                        timeouts.append(items[idx + 1])
        self.assertTrue(timeouts)
        self.assertTrue(all(t == "90s" for t in timeouts), timeouts)


if __name__ == "__main__":
    unittest.main()
