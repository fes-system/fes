"""Pinned generated-source and post-compile guards for minimal-scanout GD-ROM shared FIFO resets.

Legacy non-minimal fes_ctrl_cdc / fes_mem_cdc reset derivations have been retired.
These tests verify the retained Dreamcast GD-ROM minimal-scanout derivation and
fail-closed rejection of non-minimal inputs, mutations, and unsafe paths.
"""
import gzip
import hashlib
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("shared_fifo_reset_test", ROOT / "boards/de25nano/scanout/shared_resets.py")
S = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(S)


def _gdrom_minimal_fixture():
    fixture = json.loads(gzip.decompress((ROOT / "tests/fixtures/de25_shared_fifo_resets.json.gz").read_bytes()))
    ctrl_prefix = "peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_ctrl_cdc/"
    originals = {}
    gdrom_hashes = {}
    for gdrom_rel, _ in S.GDROM_SHA256.items():
        ctrl_rel = (gdrom_rel.removeprefix(S.GDROM_IP)
                    .replace("5zws6ca.v", "gbaclly.v"))
        ctrl_name = ctrl_prefix + ctrl_rel.replace("fes_gdrom_cdc", "fes_ctrl_cdc")
        data = fixture["sources"][ctrl_name].replace("fes_ctrl_cdc", "fes_gdrom_cdc").encode()
        originals[gdrom_rel] = data
        gdrom_hashes[gdrom_rel] = hashlib.sha256(data).hexdigest()
    parent_text = """module peripheral_subsys (
        input wire periph_clk_out_clk_clk,
        input wire rst_controller_reset_out_reset,
        input wire fes_gdrom_clock_out_clk_clk,
        input wire fes_gdrom_reset_out_reset_reset
    );
    peripheral_subsys_fes_gdrom_cdc fes_gdrom_cdc (
        .s0_clk(periph_clk_out_clk_clk),
        .s0_reset(rst_controller_reset_out_reset),
        .m0_clk(fes_gdrom_clock_out_clk_clk),
        .m0_reset(~fes_gdrom_reset_out_reset_reset)
    );
    endmodule
""".encode()
    originals[S.PARENT] = parent_text
    return originals, hashlib.sha256(parent_text).hexdigest(), gdrom_hashes


class SharedResetTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="de25-shared-reset-test-")
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.project = self.directory / "project"
        self.originals, self.parent_sha, self.gdrom_hashes = _gdrom_minimal_fixture()
        for name, data in self.originals.items():
            path = self.project / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        self.inputs = {
            "scanout": {
                "shared_fifo_resets": S.POLICY,
                "build_identity_scheme": "canonical-functional-record-v2",
                "hps_initialization": "HPS FIRST",
                "minimal_scanout": True,
                "build_id": "1" * 32,
            },
            "dreamcast": {"gdrom_integration_sha256": "b" * 64},
        }
        (self.directory / "inputs.json").write_text(json.dumps(self.inputs))

    def test_non_minimal_scanout_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "retired"):
            S.derive(self.originals, minimal_scanout=False)
        self.inputs["scanout"]["minimal_scanout"] = False
        (self.directory / "inputs.json").write_text(json.dumps(self.inputs))
        with self.assertRaisesRegex(ValueError, "retired"):
            S.apply(self.directory)

    def test_apply_and_verify_minimal_gdrom_shared_resets(self):
        with mock.patch.object(S, "DREAMCAST_GDROM_MINIMAL_PARENT_SHA256", self.parent_sha), \
                mock.patch.object(S, "GDROM_SHA256", self.gdrom_hashes):
            result = S.apply(self.directory)
            self.assertEqual(result, S.verify(self.directory))
            self.assertEqual(result["receiving_clocks_hz"], [100000000])
            self.assertEqual(result["release_edges"], 5)
            parent_text = (self.project / S.PARENT).read_text()
            self.assertIn("gdrom_periph_reset_sync", parent_text)
            self.assertIn("gdrom_holly_reset_sync", parent_text)
            self.assertNotIn("write_reset_sync", parent_text)
            self.assertNotIn("read_reset_sync", parent_text)

    def test_post_compile_wrong_receiving_clock_is_rejected(self):
        with mock.patch.object(S, "DREAMCAST_GDROM_MINIMAL_PARENT_SHA256", self.parent_sha), \
                mock.patch.object(S, "GDROM_SHA256", self.gdrom_hashes):
            S.apply(self.directory)
            parent = self.project / S.PARENT
            parent.write_text(parent.read_text().replace(".clk(fes_gdrom_clock_out_clk_clk)", ".clk(periph_clk_out_clk_clk)", 1))
            with self.assertRaisesRegex(ValueError, "derived source changed"):
                S.verify(self.directory)

    def test_retained_original_mutation_is_rejected(self):
        with mock.patch.object(S, "DREAMCAST_GDROM_MINIMAL_PARENT_SHA256", self.parent_sha), \
                mock.patch.object(S, "GDROM_SHA256", self.gdrom_hashes):
            S.apply(self.directory)
            original = self.directory / "shared-reset-originals" / sorted(self.originals)[0]
            original.write_bytes(original.read_bytes() + b"\n")
            with self.assertRaisesRegex(ValueError, "unreviewed generated input"):
                S.verify(self.directory)

    def test_foreign_policy_cannot_select_the_derivation(self):
        self.inputs["scanout"]["shared_fifo_resets"] = "foreign"
        (self.directory / "inputs.json").write_text(json.dumps(self.inputs))
        with self.assertRaisesRegex(ValueError, "canonical policy selection differs"):
            S.apply(self.directory)
        self.assertFalse((self.directory / "shared-reset-originals").exists())

    def test_symlink_cannot_modify_source_outside_the_private_project(self):
        name = sorted(self.originals)[0]
        outside = self.directory / "outside.v"
        outside.write_bytes(self.originals[name])
        path = self.project / name
        path.unlink()
        path.symlink_to(outside)
        with mock.patch.object(S, "DREAMCAST_GDROM_MINIMAL_PARENT_SHA256", self.parent_sha), \
                mock.patch.object(S, "GDROM_SHA256", self.gdrom_hashes):
            with self.assertRaisesRegex(ValueError, "unsafe generated source path"):
                S.apply(self.directory)
        self.assertEqual(outside.read_bytes(), self.originals[name])
        self.assertFalse((self.directory / "shared-reset-originals").exists())


if __name__ == "__main__":
    unittest.main()
