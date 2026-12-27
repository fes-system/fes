"""The Atari ST's raster video part under FES's factory video part checks (ADR 0013).

``fes/core.toml`` declares the part's producer and adapter. FES's own cases run
here on this shell, together with what is true only of the Atari ST.
"""
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]

# fes's scripts/cores.py and the cores/ directory here share the name `cores`.
# Give it back after the import, or the next `cores.fes-pc386` import fails.
package = sys.modules.pop("cores", None)
with patch.object(sys, "path", [str(FES / "scripts"), str(FES / "tests"), *sys.path]):
    import factory_video_evidence as evidence
    import factory_video_parts as video
sys.modules.pop("cores", None)
if package is not None:
    sys.modules["cores"] = package


class AtariStProducerEvidenceTests(evidence.ProducerEvidenceCases, unittest.TestCase):
    video = video
    core_id = "fes.atari-st"
    lane = ROOT / "tests/atari_st_video_lane.py"

    def test_legacy_companion_column_policy_is_not_widened(self):
        with self.assertRaisesRegex(ValueError, "outside its CRAM"):
            self.inspect("outside-legacy-column")

    def test_raster_part_cannot_allocate_ram(self):
        directory = Path(self.cases["direct"]["directory"])
        prepared = directory / "cart.json"
        before = prepared.read_bytes()
        try:
            changed = json.loads(before)
            changed["modules"]["cart"]["cells"]["ram"] = {"type": "MISTRAL_M10K"}
            prepared.write_bytes(self.video.canonical(changed))
            with self.assertRaisesRegex(ValueError, "must not allocate RAM"):
                self.inspect("direct")
        finally:
            prepared.write_bytes(before)

    def test_raster_part_cannot_own_dsp_or_mlab(self):
        directory = Path(self.cases["direct"]["directory"])
        prepared = directory / "cart.json"
        before = prepared.read_bytes()
        try:
            for kind in ("MISTRAL_MLAB", "MISTRAL_MUL9X9", "MISTRAL_MUL18X18", "MISTRAL_MUL18X19",
                         "MISTRAL_MUL18X19_COMBINED", "MISTRAL_MUL27X27"):
                changed = json.loads(before)
                changed["modules"]["cart"]["cells"]["owned"] = {"type": kind}
                prepared.write_bytes(self.video.canonical(changed))
                with self.subTest(kind=kind), self.assertRaisesRegex(ValueError, "owns a forbidden resource"):
                    self.inspect("direct")
        finally:
            prepared.write_bytes(before)

    def test_firmware_map_and_seed_are_bound_to_exact_recipe(self):
        shell = Path(self.cases["direct"]["shell"])
        mapping = shell / "rom-map.json"
        before = mapping.read_bytes()
        try:
            mapping.write_bytes(before + b" ")
            with self.assertRaisesRegex(ValueError, "firmware map"):
                self.inspect("direct")
        finally:
            mapping.write_bytes(before)
        directory = Path(self.cases["direct"]["directory"])
        summary = directory / "build-summary.json"
        before = summary.read_bytes()
        try:
            changed = json.loads(before)
            changed["recipe"]["placer_seed"] = 4
            summary.write_bytes(self.video.canonical(changed))
            with self.assertRaisesRegex(ValueError, "producer summary"):
                self.inspect("direct")
        finally:
            summary.write_bytes(before)


class AtariStResolverTransactionTests(evidence.ResolverTransactionCases, unittest.TestCase):
    video = video
    core_id = "fes.atari-st"

    def setUp(self):
        super().setUp()
        self.current["map"] = self.part["map"]

    def test_raster_cache_keeps_its_original_member_set(self):
        self.shell()
        self.resolve()
        self.assertEqual(list(self.cache.glob("*/direct/cart-synth.json")), [])

    def test_another_cores_profile_is_refused(self):
        self.shell()
        self.current["map"] = "fes.coleco-video.socket/1"
        with self.assertRaisesRegex(ValueError, "unsupported factory video profile"):
            self.resolve()
        self.assertEqual(self.builder.call_count, 0)

    def test_sealed_companion_and_parts_are_reused_without_producer_invocation(self):
        self.shell()
        first = self.resolve()
        second = self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)
        self.assertEqual(first["inputs"], second["inputs"])
        self.assertEqual(len(list(self.cache.parent.glob("core-video-shells/*/rom-map.json"))), 1)

    def test_missing_sealed_native_synthesis_evidence_is_not_rebuilt(self):
        self.shell()
        self.resolve()
        evidence = next(self.cache.parent.glob("core-video-shells/*/rom-map.json"))
        evidence.parent.chmod(0o755)
        evidence.unlink()
        evidence.parent.chmod(0o555)
        with self.assertRaisesRegex(ValueError, "unexpected members"):
            self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)


if __name__ == "__main__":
    unittest.main()
