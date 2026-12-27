import copy
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

from scripts import factory_video_parts as video
from tests.factory_video_evidence import ProducerEvidenceCases, ResolverTransactionCases


class VideoIndexTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.tree = self.root / "tree"
        self.addCleanup(lambda: video._remove(self.tree))
        self.package_id = "a" * 64
        self.files = {}
        parts = []
        for profile, identity in (("direct", "b" * 64), ("scanlines", "c" * 64)):
            relative = f"{self.package_id}/{identity}.tar"
            archive = (profile + " opaque archive").encode()
            self.files[relative] = archive
            parts.append(dict(profile=profile, part_id=identity, archive_path=relative,
                              archive_sha256=hashlib.sha256(archive).hexdigest(), archive_size=len(archive)))
        self.index = dict(version=1, packages=[dict(package_id=self.package_id, parts=parts)])

    def publish(self, index=None):
        return video._publish(self.tree, self.files | {"index.json": video.canonical(index or self.index)})

    def test_inspector_payload_uses_resolved_cuda_router(self):
        recipe = video.recipes.recipe_for('fes.coleco')
        completed = subprocess.CompletedProcess([], 0, stdout=b'{}', stderr=b'')
        with patch.object(video.recipes.shutil, 'which',
                          side_effect=lambda name, path=None: '/tool/nvcc' if name == 'nvcc' else None), \
                patch.object(video.subprocess, 'run', return_value=completed) as run:
            self.assertEqual(video._inspect(self.root, 'part', {'profile': 'direct'}, recipe, {}), {})
        self.assertEqual(json.loads(run.call_args.kwargs['input'])['gpu_router'], 'CUDA')
        self.assertEqual(run.call_args.kwargs['env']['FES_TOOLCHAIN_GPU_ROUTER'], 'CUDA')
        self.assertEqual(run.call_args.kwargs['env']['FES_TOOLCHAIN_CUDA_ARCHITECTURES'], '86')

    def rewrite(self, name, data):
        path = self.tree / name
        path.chmod(0o644)
        path.write_bytes(data)
        path.chmod(0o444)

    def test_closed_inventory_is_canonical_sealed_and_idempotent(self):
        self.publish()
        self.assertEqual(video.read_index(self.tree), self.index)
        before = (self.tree / "index.json").stat().st_ino
        self.publish()
        self.assertEqual((self.tree / "index.json").stat().st_ino, before)
        self.assertEqual((self.tree / "index.json").stat().st_mode & 0o777, 0o444)
        self.assertEqual((self.tree / self.package_id).stat().st_mode & 0o777, 0o555)

    def test_canonical_json_and_exact_schema(self):
        self.publish()
        for data in (json.dumps(self.index, indent=2).encode(), video.canonical(self.index)[:-1],
                     video.canonical(self.index | {"extra": 1}),
                     video.canonical(self.index | {"version": True}),
                     video.canonical(dict(version=1, packages=[]))):
            with self.subTest(data=data[:60]):
                self.rewrite("index.json", data)
                with self.assertRaises(ValueError):
                    video.read_index(self.tree)

    def test_profiles_order_duplicates_and_exact_pair(self):
        self.publish()
        original = self.index["packages"][0]["parts"]
        for parts in (list(reversed(original)), original[:1], [original[0], original[0]],
                      [original[0], original[1] | {"profile": "crt"}],
                      [original[0], original[1] | {"part_id": original[0]["part_id"]}]):
            with self.subTest(parts=parts):
                changed = copy.deepcopy(self.index)
                changed["packages"][0]["parts"] = parts
                self.rewrite("index.json", video.canonical(changed))
                with self.assertRaises(ValueError):
                    video.read_index(self.tree)

    def test_path_traversal_digest_size_and_boolean_size_rejected(self):
        self.publish()
        for change in ({"archive_path": "../outside.tar"}, {"archive_path": "b" * 64 + "/bad.tar"},
                       {"archive_sha256": "0" * 64}, {"archive_size": 1},
                       {"archive_size": True}, {"archive_size": video.MAX_ARCHIVE_BYTES + 1}):
            with self.subTest(change=change):
                changed = copy.deepcopy(self.index)
                changed["packages"][0]["parts"][0].update(change)
                self.rewrite("index.json", video.canonical(changed))
                with self.assertRaises(ValueError):
                    video.read_index(self.tree)

    def test_hash_tampering_and_unsealed_or_linked_members(self):
        self.publish()
        relative = self.index["packages"][0]["parts"][0]["archive_path"]
        self.rewrite(relative, b"tampered")
        with self.assertRaisesRegex(ValueError, "digest or size"):
            video.read_index(self.tree)
        self.rewrite(relative, self.files[relative])
        (self.tree / relative).chmod(0o400)
        with self.assertRaisesRegex(ValueError, "required mode"):
            video.read_index(self.tree)
        (self.tree / relative).chmod(0o444)
        (self.tree / self.package_id).chmod(0o755)
        (self.tree / relative).unlink()
        (self.tree / relative).symlink_to(self.root / "elsewhere")
        with self.assertRaisesRegex(ValueError, "linked or special"):
            video.read_index(self.tree, sealed=False)

    def test_unlisted_tree_members_rejected_and_publication_does_not_replace(self):
        self.publish()
        self.tree.chmod(0o755)
        (self.tree / "unexpected").mkdir()
        (self.tree / "unexpected").chmod(0o555)
        self.tree.chmod(0o555)
        with self.assertRaisesRegex(ValueError, "unexpected members"):
            video.read_index(self.tree)
        with self.assertRaisesRegex(ValueError, "immutable video artifacts differ"):
            self.publish()

    def test_failed_publication_leaves_no_partial_destination(self):
        original = Path.rename
        def fail(path, destination):
            if path.name.startswith(".publish-video-"):
                raise OSError("injected rename failure")
            return original(path, destination)
        with patch.object(Path, "rename", fail), self.assertRaisesRegex(OSError, "injected"):
            self.publish()
        self.assertFalse(self.tree.exists())
        self.assertEqual(list(self.root.iterdir()), [])


class RealProducerEvidenceTests(ProducerEvidenceCases, unittest.TestCase):
    video = video

    def test_session_display_resource_cannot_be_owned_by_video_part(self):
        directory = Path(self.cases["direct"]["directory"])
        path = directory / "cart.json"
        before = path.read_bytes()
        try:
            prepared = json.loads(before)
            prepared["modules"]["cart"]["cells"]["session_display"] = {
                "type": "cyclonev_hps_interface_fpga2sdram"
            }
            path.write_bytes(video.canonical(prepared))
            with self.assertRaisesRegex(ValueError, "video part owns a forbidden resource"):
                self.inspect("direct")
        finally:
            path.write_bytes(before)


class NativeProducerEvidenceTests(ProducerEvidenceCases, unittest.TestCase):
    video = video
    lane = "native"

    def test_legacy_companion_column_policy_is_not_widened(self):
        self.inspect("inside-legacy-column")
        with self.assertRaisesRegex(ValueError, "outside its CRAM"):
            self.inspect("outside-legacy-column")

    def test_original_synthesis_and_normalized_clock_proof_are_required(self):
        directory = Path(self.cases["direct"]["directory"])
        for name, mutate, expected in (
                ("cart-synth.json", lambda data: data["modules"]["cart"]["cells"]["ram0"]["parameters"].update(CFG_DUAL_CLOCK=0), "mixed-width SDP"),
                ("cart.json", lambda data: data["modules"]["cart"]["cells"]["ram0"]["parameters"].update(CFG_MIXED_WIDTH=0), "proven clock normalization"),
                ("build-summary.json", lambda data: data["native_clock_boundary"].update(synth_sha256="0" * 64), "clock normalization evidence"),
                ("build-summary.json", lambda data: data.update(cram_policy="legacy-columns-v1"), "containment policy"),
                ("build-summary.json", lambda data: data.update(preview_matches_routed_cram=False), "preview differs")):
            path = directory / name
            before = path.read_bytes()
            try:
                changed = json.loads(before)
                mutate(changed)
                path.write_bytes(video.canonical(changed))
                with self.subTest(name=name, expected=expected), self.assertRaisesRegex(ValueError, expected):
                    self.inspect("direct")
            finally:
                path.write_bytes(before)

    def test_synthesized_snapshot_cannot_change_before_validation(self):
        with self.assertRaisesRegex(ValueError, "evidence changed after snapshot"):
            self.inspect("direct", evidence_sha256={"cart-synth.json": "0" * 64})

    def test_native_inputs_cannot_be_validated_under_raster_profile(self):
        current = copy.deepcopy(self.cases["direct"]["current"])
        current["map"] = "fes.coleco-video.socket/1"
        with self.assertRaisesRegex(ValueError, "different shell profile"):
            self.inspect("direct", current=current)


class VideoShellAdmissionTests(unittest.TestCase):
    def test_shared_shell_profile_vectors(self):
        path = (Path(__file__).resolve().parents[1] / "sources/FogCast/internal/targetimage/testdata"
                / "factory-video-shells.json")
        for case in json.loads(path.read_text()):
            with self.subTest(case=case["name"]):
                if case["expect"] == "error":
                    with self.assertRaises(ValueError):
                        video.video_shell_profile(case["descriptor"])
                else:
                    self.assertEqual(video.video_shell_profile(case["descriptor"]) or "", case["expect"])

    def descriptor(self, interface):
        return {"format": 2, "core": {"id": "fes.coleco"},
                "abi": {"id": "fes.application", "major": 1, "minor": 0},
                "interfaces": [{"id": interface, "major": 1, "minor": 0, "required": False}]}

    def test_each_exact_marker_selects_only_its_own_closed_profile(self):
        for interface, profile in video.VIDEO_INTERFACES.items():
            self.assertEqual(video.video_shell_profile(self.descriptor(interface)), profile)
        self.assertIsNone(video.video_shell_profile({"interfaces": []}))

    def test_duplicate_mixed_or_mutated_markers_are_rejected(self):
        for interface in video.VIDEO_INTERFACES:
            original = self.descriptor(interface)
            for key, value in (("major", 2), ("major", True), ("minor", 1),
                               ("minor", False), ("required", True), ("required", 0),
                               ("unknown", 1)):
                descriptor = copy.deepcopy(original)
                descriptor["interfaces"][0][key] = value
                with self.subTest(interface=interface, key=key, value=value), self.assertRaises(ValueError):
                    video.video_shell_profile(descriptor)
            for other in video.VIDEO_INTERFACES:
                descriptor = copy.deepcopy(original)
                descriptor["interfaces"] += self.descriptor(other)["interfaces"]
                with self.assertRaises(ValueError):
                    video.video_shell_profile(descriptor)

    def test_coleco_admits_format2_and_exact_format4_bios_and_cartridge(self):
        original = self.descriptor("fes.fabric.video.native-pixels")
        self.assertEqual(video.video_shell_profile(original), video.NATIVE_MAP)
        bios = {"id": "coleco-bios", "role": "firmware", "source_size": 8192, "source_offset": 0}
        cart = {"id": "coleco-cart", "role": "cartridge", "source_size": 16384, "source_offset": 8192}
        linked = original | {"format": 4, "roms": [bios, cart]}
        self.assertEqual(video.video_shell_profile(linked), video.NATIVE_MAP)
        for changed in ({"format": 3}, {"format": 2.0}, {"format": 4},
                        {"core": {"id": "fes.pong"}},
                        {"abi": {"id": "fes.application", "major": 2, "minor": 0}},
                        {"format": 3, "rom": {"role": "cartridge", "source_size": 16384}},
                        {"format": 4, "roms": [cart, bios]},
                        {"format": 4, "roms": [bios, cart | {"source_size": 131072}]},
                        {"format": 4, "roms": [bios]}):
            with self.assertRaises(ValueError):
                video.video_shell_profile(original | changed)


    def test_st_requires_firmware_computer_and_raster_marker(self):
        descriptor = self.descriptor("fes.fabric.video.raster-rgb888")
        descriptor.update(format=3, core={"id": "fes.atari-st"},
                          abi={"id": "fes.computer", "major": 1, "minor": 0},
                          rom={"role": "firmware"})
        descriptor["interfaces"].append({"id": "fes.expansion.atari-st-bus", "major": 1,
                                         "minor": 0, "required": False})
        self.assertEqual(video.video_shell_profile(descriptor), video.ST_MAP)
        for change in ({"format": 2}, {"rom": []}, {"rom": {"role": "cartridge"}},
                       {"abi": {"id": "fes.application", "major": 1, "minor": 0}},
                       {"interfaces": self.descriptor("fes.fabric.video.native-pixels")["interfaces"]},
                       {"interfaces": descriptor["interfaces"][:1]}):
            with self.subTest(change=change), self.assertRaises(ValueError):
                video.video_shell_profile(descriptor | change)


class ResolverTransactionTests(ResolverTransactionCases, unittest.TestCase):
    video = video


class VideoPartProducerLaunchTests(unittest.TestCase):
    def test_producer_launch_forwards_selected_cuda_router(self):
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            archive = source / "build/video-parts/direct/part.tar"
            archive.parent.mkdir(parents=True)
            archive.write_bytes(b"fixture archive")
            completed = subprocess.CompletedProcess([], 0, stdout=str(archive) + "\n")
            recipe = video.recipes.recipe_for("fes.coleco")
            with patch.object(video.subprocess, "run", return_value=completed) as run, \
                    patch.object(video.recipes.shutil, "which",
                                 side_effect=lambda name, path=None: "/tool/nvcc" if name == "nvcc" else None):
                result = video._build_part(source, source / "shell", source / "package",
                                           "direct", recipe, {"PATH": "/tool"})
            args = [str(part) for part in run.call_args.args[0]]
            self.assertEqual(result, archive)
            self.assertIn("--gpu-router", args)
            self.assertEqual(args[args.index("--gpu-router") + 1], "CUDA")
            self.assertEqual(run.call_args.kwargs["env"]["FES_TOOLCHAIN_GPU_ROUTER"], "CUDA")


class VideoPartProducerFailureTests(unittest.TestCase):
    def test_process_failure_is_a_value_error(self):
        def fail(args, **kwargs):
            raise subprocess.CalledProcessError(1, args)

        with patch.object(video.subprocess, "run", side_effect=fail):
            with self.assertRaises(ValueError) as caught:
                video._build_part(
                    Path("/src"), Path("/shell"), Path("/pkg"), "scanlines",
                    video.recipes.recipe_for("fes.coleco"), {})
        self.assertRegex(str(caught.exception), "status 1")
        self.assertIsInstance(caught.exception.__cause__, subprocess.CalledProcessError)


if __name__ == "__main__":
    unittest.main()
