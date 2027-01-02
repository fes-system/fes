import hashlib
import io
import json
from pathlib import Path
import sys
import tempfile
import tarfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import core_dev_accept as accept
from tests import family_recipes

setUpModule, tearDownModule = family_recipes.registered(lambda: sys.modules["recipes"])


class PreparedAcceptanceTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.package = "a" * 64
        self.revision = "b" * 40
        self.selection = ('format = 2\nkind = "core-package"\ncore_id = "fes.pong"\n'
                          f'package_id = "{self.package}"\npayload_sha256 = "{"c" * 64}"\n'
                          f'misteross_revision = "{self.revision}"\n'
                          f'mister_packages_revision = "{self.revision}"\n')
        self.data = {"format": 1, "core_id": "fes.pong", "package_id": self.package,
                     "sources": {k: self.revision for k in
                                 ("FogCast", "libmister-runtime", "misteross", "mister-packages")},
                     "archive": self.file("core.fcore", b"fixture archive"),
                     "selection": {**self.file("fes-pong.package-selection.toml", self.selection.encode()),
                                   "manifest_sha256": "d" * 64, "payload_sha256": "c" * 64}}
        del self.data["selection"]["size"]
        self.receipt = self.root / "prepared.json"
        self.write()

    def file(self, name, content):
        (self.root / name).write_bytes(content)
        return {"path": name, "sha256": hashlib.sha256(content).hexdigest(), "size": len(content)}

    def write(self):
        self.receipt.write_text(json.dumps(self.data))

    def make_v2(self):
        self.data["format"] = 2
        self.data["sources"]["misteross"] = "e" * 40
        sidecar = {"format": 1, "selected_repository": "https://example.com/fes.git",
                   "selected_revision": "e" * 40, "selected_source_path": "sources/misteross",
                   "original_repository": "https://example.com/misteross.git",
                   "original_revision": self.revision, "original_source_path": ".",
                   "functional_inputs_sha256": "f" * 64, "original_record_sha256": "1" * 64,
                   "selected_record_sha256": "2" * 64, "package_id": self.package,
                   "core_rbf_sha256": "c" * 64}
        self.write_v2_sidecar(sidecar)
        return sidecar

    def write_v2_sidecar(self, sidecar):
        record = self.file("fes-pong.package-selection.provenance.json", json.dumps(sidecar).encode())
        record.pop("size")
        self.data["source_selection"] = record
        self.write()

    def test_v2_cached_original_revision_is_distinct_from_current_selection(self):
        self.make_v2()
        provenance = {}
        args = accept.candidate_arguments(self.receipt, provenance)
        self.assertEqual(args[args.index("--expected-package-id") + 1], self.package)
        self.assertEqual(provenance["source_selection_sha256"], self.data["source_selection"]["sha256"])
        self.data["format"] = 1
        self.data.pop("source_selection")
        self.write()
        with self.assertRaisesRegex(ValueError, "selection differs"):
            accept.candidate_arguments(self.receipt)

    def test_v2_source_identity_fields_are_strict_and_consistent(self):
        original = self.make_v2()
        mutations = {"format": True, "selected_revision": "a" * 40,
                     "original_revision": "e" * 40, "package_id": "e" * 64,
                     "core_rbf_sha256": "e" * 64, "functional_inputs_sha256": "bad",
                     "original_record_sha256": "x" * 64, "selected_record_sha256": None,
                     "selected_repository": "https://user:secret@example.com/repo",
                     "original_repository": "http://example.com/repo",
                     "selected_source_path": "sources/../misteross", "original_source_path": "/absolute",
                     "unexpected": "field"}
        for key, value in mutations.items():
            with self.subTest(key=key):
                self.write_v2_sidecar({**original, key: value})
                with self.assertRaises(ValueError):
                    accept.candidate_arguments(self.receipt)
        for path in ("sources//misteross", "./sources", "sources/", "sources\\misteross", ""):
            self.write_v2_sidecar({**original, "selected_source_path": path})
            with self.assertRaises(ValueError):
                accept.candidate_arguments(self.receipt)

    def test_design_v1_and_pc386_receipt_digest_are_strict(self):
        original = self.make_v2()
        design = {'identity_policy': 'design-v1', 'design_id': '3' * 32,
                  'built_toolchain_id': '4' * 64, 'built_record_id': '5' * 64,
                  'built_with': {'yosys': 'synthetic'}, 'built_pins': {}, 'selected_pins': {},
                  'built_toolchain_inputs': {}, 'selected_toolchain_inputs': {},
                  'toolchain_update_available': False, 'pc386_evidence_sha256': '6' * 64}
        self.write_v2_sidecar({**original, **design})
        self.assertIn('--expected-package-id', accept.candidate_arguments(self.receipt))
        for change in ({'pc386_evidence_sha256': 'bad'}, {'built_record_id': 'bad'},
                       {'identity_policy': 'unknown'}, {'toolchain_update_available': 1}):
            with self.subTest(change=change):
                self.write_v2_sidecar({**original, **design, **change})
                with self.assertRaises(ValueError):
                    accept.candidate_arguments(self.receipt)
        incomplete = dict(design)
        incomplete.pop('built_pins')
        self.write_v2_sidecar({**original, **incomplete})
        with self.assertRaises(ValueError):
            accept.candidate_arguments(self.receipt)

    def test_design_v2_evidence_reuse_provenance_is_accepted_and_strict(self):
        # #1984 S3: scripts/bundle.py emits these fields when a sealed pc386
        # design-v2 package is reused after an evidence-only change.
        original = self.make_v2()
        design = {'identity_policy': 'design-v2', 'design_id': '3' * 32,
                  'built_toolchain_id': '4' * 64, 'built_record_id': '5' * 64,
                  'built_with': {'yosys': 'synthetic'}, 'built_pins': {}, 'selected_pins': {},
                  'built_toolchain_inputs': {}, 'selected_toolchain_inputs': {},
                  'toolchain_update_available': False, 'pc386_evidence_sha256': '6' * 64}
        fresh = {'pc386_evidence_drift': ['cores/fes-common/sim/i386/lockstep_tb.cpp'],
                 'pc386_fresh_lockstep_sha256': '7' * 64}
        for accepted in (design, {**design, **fresh}):
            with self.subTest(accepted=sorted(accepted)):
                self.write_v2_sidecar({**original, **accepted})
                self.assertIn('--expected-package-id', accept.candidate_arguments(self.receipt))
        refused = (
            ('fresh lockstep digest without the drift', {**design, 'pc386_fresh_lockstep_sha256': '7' * 64}),
            ('drift without the fresh lockstep digest', {**design, 'pc386_evidence_drift': fresh['pc386_evidence_drift']}),
            ('fresh lockstep reuse on a design-v1 record', {**design, **fresh, 'identity_policy': 'design-v1'}),
            ('fresh lockstep reuse without the sealed evidence', {k: v for k, v in {**design, **fresh}.items()
                                                                 if k != 'pc386_evidence_sha256'}),
            ('a bad fresh lockstep digest', {**design, **fresh, 'pc386_fresh_lockstep_sha256': 'bad'}),
            ('an empty drift', {**design, **fresh, 'pc386_evidence_drift': []}),
            ('an unsorted drift', {**design, **fresh, 'pc386_evidence_drift': ['b', 'a']}),
            ('a path escaping the source', {**design, **fresh, 'pc386_evidence_drift': ['../x']}),
            ('an absolute path', {**design, **fresh, 'pc386_evidence_drift': ['/x']}))
        for case, fields in refused:
            with self.subTest(case=case):
                self.write_v2_sidecar({**original, **fields})
                with self.assertRaises(ValueError):
                    accept.candidate_arguments(self.receipt)

    def test_v2_changed_sidecar_fails_before_runner(self):
        self.make_v2()
        path = self.root / self.data["source_selection"]["path"]
        path.write_text("{}")
        with patch.object(accept.isolated, "main") as runner:
            self.assertEqual(accept.main(["--prepared", str(self.receipt)]), 1)
        runner.assert_not_called()

    def test_v2_sidecar_version_presence_and_boundaries(self):
        self.make_v2()
        saved = dict(self.data["source_selection"])
        for mutation in (lambda: self.data.pop("source_selection"),
                         lambda: self.data.update(format=1),
                         lambda: self.data["source_selection"].update(path="other.json"),
                         lambda: self.data["source_selection"].update(size=1)):
            self.data["format"] = 2
            self.data["source_selection"] = dict(saved)
            mutation()
            self.write()
            with self.assertRaises(ValueError):
                accept.candidate_arguments(self.receipt)
        self.data["format"] = 2
        self.data["source_selection"] = saved
        self.write()
        path = self.root / saved["path"]
        path.write_bytes(b"x" * 65537)
        with self.assertRaisesRegex(ValueError, "exceeds"):
            accept.candidate_arguments(self.receipt)
        path.unlink()
        path.symlink_to(self.root / "core.fcore")
        with self.assertRaises(OSError):
            accept.candidate_arguments(self.receipt)

    def test_forwards_exact_candidate_and_media(self):
        self.data["library_media"] = self.file("media.bin", b"rom")
        self.write()
        args = accept.candidate_arguments(self.receipt)
        self.assertEqual(args[args.index("--expected-package-id") + 1], self.package)
        self.assertEqual(args[args.index("--archive") + 1], str(self.root / "core.fcore"))
        self.assertEqual(args[args.index("--library-media") + 1], str(self.root / "media.bin"))
        self.assertNotIn("--execute", args)
        self.assertNotIn("--expected-target-id", args)

    def test_forwards_prepared_exact_shell_video_inventory_and_rejects_changed_part(self):
        from test_package_acceptance import _write_video_parts
        self.make_v2()
        # The Atari ST's recipe lives in its family repository; only its video profiles matter here.
        recipe = patch("recipes.recipe_for", return_value=SimpleNamespace(video_profiles=("direct", "scanlines")))
        recipe.start(); self.addCleanup(recipe.stop)
        self.data["core_id"] = "fes.atari-st"
        selection = self.selection.replace('"fes.pong"', '"fes.atari-st"').encode()
        selected = self.file("fes-pong.package-selection.toml", selection)
        self.data["selection"]["sha256"] = selected["sha256"]
        manifest = b'''format = 3
[core]
id = "fes.atari-st"
[abi]
id = "fes.computer"
major = 1
minor = 0
[rom]
role = "firmware"
[[interfaces]]
id = "fes.expansion.atari-st-bus"
major = 1
minor = 0
required = false
[[interfaces]]
id = "fes.fabric.video.raster-rgb888"
major = 1
minor = 0
required = false
'''
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w") as stream:
            member = tarfile.TarInfo("manifest.toml"); member.size = len(manifest)
            stream.addfile(member, io.BytesIO(manifest))
        self.data["archive"] = self.file("core.fcore", archive.getvalue())
        tree, digest = _write_video_parts(self.root, self.package)
        tree = tree.rename(self.root / "core-video-parts")
        self.data["video_parts"] = self.file("fes-core-video-parts.json", (tree / "index.json").read_bytes())
        self.write()
        args = accept.candidate_arguments(self.receipt)
        self.assertEqual(args[args.index("--video-parts") + 1], str(tree))
        self.assertEqual(args[args.index("--expected-video-parts-sha256") + 1], digest)
        archive = next((tree / self.package).glob("*.tar"))
        archive.chmod(0o644); archive.write_bytes(b"changed"); archive.chmod(0o444)
        with patch.object(accept.isolated, "main") as runner:
            self.assertEqual(accept.main(["--prepared", str(self.receipt)]), 1)
            runner.assert_not_called()

    def test_changed_bytes_fail_before_runner(self):
        (self.root / "core.fcore").write_bytes(b"changed")
        with patch.object(accept.isolated, "main") as runner:
            self.assertEqual(accept.main(["--prepared", str(self.receipt)]), 1)
        runner.assert_not_called()

    def test_symlinked_archive_rejected(self):
        (self.root / "other").write_bytes(b"fixture archive")
        (self.root / "core.fcore").unlink()
        (self.root / "core.fcore").symlink_to(self.root / "other")
        with self.assertRaises(OSError):
            accept.candidate_arguments(self.receipt)

    def test_changed_media_fails_before_runner(self):
        self.data["library_media"] = self.file("media.bin", b"rom")
        self.write()
        (self.root / "media.bin").write_bytes(b"new")
        with patch.object(accept.isolated, "main") as runner:
            self.assertEqual(accept.main(["--prepared", str(self.receipt)]), 1)
        runner.assert_not_called()

    def test_bad_receipt_rejected(self):
        for mutation in (
            lambda: self.data.update(format=True),
            lambda: self.data["archive"].update(path="../other"),
            lambda: self.data["archive"].update(size=True),
            lambda: self.data.update(package_id="e" * 64),
            lambda: self.data.update(unexpected=True),
        ):
            original = json.loads(json.dumps(self.data))
            mutation()
            self.write()
            with self.assertRaises(ValueError):
                accept.candidate_arguments(self.receipt)
            self.data = original

    def test_identity_override_rejected_even_equal_value(self):
        for flag in accept.OWNED:
            with self.subTest(flag=flag), patch.object(accept.isolated, "main") as runner:
                self.assertEqual(accept.main(["--prepared", str(self.receipt), flag + "=value"]), 1)
                runner.assert_not_called()

    def platform_options(self):
        return ["--host-binary", "/host", "--expected-host-sha256", "e" * 64,
                "--container-image", "sha256:" + "f" * 64, "--host-config", "/private",
                "--evidence-dir", "/new", "--expected-target-id", "authorized",
                "--expected-bundle-id", "a" * 64,
                "--expected-base-image-sha256", "b" * 64,
                "--new-entry-title", "Pong diagnostic"]

    def test_abbreviated_override_rejected(self):
        with patch.object(accept.isolated, "main") as runner, self.assertRaises(SystemExit):
            accept.main(["--prepared", str(self.receipt), *self.platform_options(), "--arch", "/other"])
        runner.assert_not_called()

    def test_delegates_without_reimplementing_lifecycle(self):
        with patch.object(accept.isolated, "main", return_value=7) as runner:
            self.assertEqual(accept.main(["--prepared", str(self.receipt),
                                         *self.platform_options(), "--execute"]), 7)
            self.assertIn("--execute", runner.call_args.args[0])
            self.assertIn("authorized", runner.call_args.args[0])

    def test_missing_execute_rejected_before_container_operations(self):
        with patch.object(accept.isolated, "execute_isolated") as execute:
            self.assertEqual(accept.main(["--prepared", str(self.receipt), *self.platform_options()]), 2)
        execute.assert_not_called()

    def test_explicit_input_options_forward_without_inference(self):
        diagnostic = self.root / "events.json"
        diagnostic.write_text('{"format":1}')
        expected = hashlib.sha256(diagnostic.read_bytes()).hexdigest()
        with patch.object(accept.isolated, "main", return_value=7) as runner:
            self.assertEqual(accept.main([
                "--prepared", str(self.receipt), *self.platform_options(),
                "--input-events", str(diagnostic), "--expected-input-sha256", expected,
                "--input-timeout", "3", "--execute"]), 7)
        forwarded = runner.call_args.args[0]
        self.assertEqual(forwarded[forwarded.index("--input-events") + 1], str(diagnostic))
        self.assertEqual(forwarded[forwarded.index("--expected-input-sha256") + 1], expected)

    def test_success_binds_exact_preparation_receipt(self):
        evidence = self.root / "evidence"
        evidence.mkdir()
        options = self.platform_options()
        options[options.index("--evidence-dir") + 1] = str(evidence)
        expected = hashlib.sha256(self.receipt.read_bytes()).hexdigest()
        with patch.object(accept.isolated, "main", return_value=0):
            self.assertEqual(accept.main(["--prepared", str(self.receipt), *options, "--execute"]), 0)
        recorded = json.loads((evidence / "preparation.json").read_text())
        self.assertEqual(recorded["prepared_sha256"], expected)
        self.assertEqual(recorded["package_id"], self.package)

    def test_family_packages_in_plain_fes(self):
        # Qualification, the kit worker and the catalog have only the ordinary FES
        # checkout and a prepared receipt. No family's recipe is in it.
        for core, family, board, sourced in (
                ("fes.nds", "nds", "de25-nano", True), ("fes.demo-1200", "demo", "de25-nano", True),
                ("fes.demo", "demo", "de10-nano", False)):
            with self.subTest(core=core):
                self.setUp()
                self.check_family_package(core, "https://github.com/fes-system/fes-" + family, board, sourced)

    def check_family_package(self, core, repo, board, sourced):
        native = dict(repo=repo, commit="9" * 40, assembled=self.revision, fes_ref="8" * 40)
        self.data["core_id"] = core
        sidecar = self.make_v2()
        self.data["sources"]["misteross"] = self.revision
        sidecar.update(selected_repository=repo, original_repository=repo, selected_revision=self.revision)
        self.write_v2_sidecar(sidecar)
        selected = self.file("fes-pong.package-selection.toml", self.selection.replace("fes.pong", core).encode())
        self.data["selection"]["sha256"] = selected["sha256"]
        platform = board.replace("-", "_")
        source = f'[source]\nrepository = "{repo}"\nrevision = "{native["commit"]}"\n'
        manifest = (f'format = 2\n[core]\nid = "{core}"\n[target]\nplatform = "{platform}"\n'
                    f'programming_profile = "de25-linux-computer-v1"\n'
                    f'[build]\nrepository = "{repo}"\nrevision = "{native["assembled"]}"\n')

        def archive(text):
            body = text.encode()
            buf = io.BytesIO()
            with tarfile.open(fileobj=buf, mode="w") as stream:
                info = tarfile.TarInfo("manifest.toml")
                info.size = len(body)
                stream.addfile(info, io.BytesIO(body))
            self.data["archive"] = self.file("core.fcore", buf.getvalue())
            self.data["selection"]["manifest_sha256"] = hashlib.sha256(body).hexdigest()
            self.write()

        # A producer that writes no [source] table is fine, except for the DS,
        # whose kit smoke reads it. A table that is there must match the pin.
        archive(manifest)
        if core == "fes.nds":
            with self.assertRaisesRegex(ValueError, "native pin"):
                accept.candidate_arguments(self.receipt, native=native)
        else:
            accept.candidate_arguments(self.receipt, native=native)
        archive(manifest + source.replace(native["commit"], "7" * 40))
        with self.assertRaisesRegex(ValueError, "native pin"):
            accept.candidate_arguments(self.receipt, native=native)
        if sourced:
            manifest += source
        archive(manifest)
        for selected_board in (None, board):
            provenance = {}
            args = accept.candidate_arguments(self.receipt, provenance, board=selected_board, native=native)
            self.assertEqual(args[args.index("--expected-core-id") + 1], core)
            self.assertEqual(provenance["source_selection_sha256"], self.data["source_selection"]["sha256"])
        with self.assertRaisesRegex(ValueError, "unknown format-2 recipe"):
            accept.candidate_arguments(self.receipt)
        with self.assertRaisesRegex(ValueError, "differs from selected board"):
            accept.candidate_arguments(self.receipt, native=native,
                                       board="de10-nano" if board == "de25-nano" else "de25-nano")
        for key in ("repo", "commit", "assembled", "fes_ref"):
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "native pin"):
                accept.candidate_arguments(self.receipt, native={**native, key: "foreign"})
        for old in (repo, f'"{core}"', native["assembled"], platform,
                    *([native["commit"]] if sourced else []),
                    *(["de25-linux-computer-v1"] if core == "fes.nds" else [])):
            archive(manifest.replace(old, '"foreign"' if old.startswith('"') else "foreign"))
            with self.subTest(field=old), self.assertRaisesRegex(ValueError, "native pin"):
                accept.candidate_arguments(self.receipt, board=board, native=native)
        archive(manifest + '[[interfaces]]\nid="fes.fabric.video.raster-rgb888"\n')
        with self.assertRaisesRegex(ValueError, "factory video"):
            accept.candidate_arguments(self.receipt, native=native)
        archive(manifest)
        self.data["video_parts"] = {}
        self.write()
        with self.assertRaisesRegex(ValueError, "video parts"):
            accept.candidate_arguments(self.receipt, native=native)
        self.data.pop("video_parts")
        self.write_v2_sidecar(dict(sidecar, original_repository="https://example.invalid"))
        with self.assertRaisesRegex(ValueError, "source selection differs from the native assembly"):
            accept.candidate_arguments(self.receipt, native=native)
        self.data["format"] = 1
        self.data.pop("source_selection")
        self.write()
        with self.assertRaisesRegex(ValueError, "source-bound"):
            accept.candidate_arguments(self.receipt, native=native)

    def test_v2_de25_only_core_resolves_board_from_archive_and_rejects_mismatch(self):
        self.make_v2()
        self.data["core_id"] = "fes.pcp5"
        self.selection = ('format = 2\nkind = "core-package"\ncore_id = "fes.pcp5"\n'
                          f'package_id = "{self.package}"\npayload_sha256 = "{"c" * 64}"\n'
                          f'misteross_revision = "{self.revision}"\n'
                          f'mister_packages_revision = "{self.revision}"\n')
        selection = self.file("fes-pcp5.package-selection.toml", self.selection.encode())
        selection.pop("size")
        self.data["selection"] = {**selection, "manifest_sha256": "d" * 64, "payload_sha256": "c" * 64}
        sidecar = json.loads((self.root / "fes-pong.package-selection.provenance.json").read_text())
        prov_record = self.file("fes-pcp5.package-selection.provenance.json", json.dumps(sidecar).encode())
        prov_record.pop("size")
        self.data["source_selection"] = prov_record
        archive = io.BytesIO()
        manifest = b'format = 5\n\n[target]\nplatform = "de25_nano"\n'
        with tarfile.open(fileobj=archive, mode="w") as stream:
            member = tarfile.TarInfo("manifest.toml")
            member.size = len(manifest)
            stream.addfile(member, io.BytesIO(manifest))
        self.data["archive"] = self.file("core.fcore", archive.getvalue())
        self.write()

        provenance = {}
        args = accept.candidate_arguments(self.receipt, provenance)
        self.assertEqual(provenance["core_id"], "fes.pcp5")
        self.assertEqual(args[args.index("--expected-core-id") + 1], "fes.pcp5")

        explicit_provenance = {}
        accept.candidate_arguments(self.receipt, explicit_provenance, board="de25-nano")
        self.assertEqual(explicit_provenance, provenance)

        with self.assertRaisesRegex(ValueError, "differs from selected board"):
            accept.candidate_arguments(self.receipt, board="de10-nano")


if __name__ == "__main__":
    unittest.main()
