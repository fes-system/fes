import hashlib
import json
import os
from pathlib import Path
import sys
import subprocess
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import nightly_catalog


SPEC = '''publisher_id = "org.fes.official"
channel = "stable"

[[cores]]
core_id = "fes.zx81"
release_scope = "v1"
archive = "fcore/de10_nano/fes.zx81.fcore"

[[cores]]
core_id = "fes.zx81"
release_scope = "v1"
archive = "fcore/de25_nano/fes.zx81.fcore"

  [cores.compatibility]
  platform = "de25_nano"

[[cores]]
core_id = "fes.pong"
release_scope = "held-back"
archive = "fcore/de10_nano/fes.pong.fcore"
'''


class NightlySpecTest(unittest.TestCase):
    def spec(self, text=SPEC):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        path = Path(tmp.name) / "official.toml"
        path.write_text(text)
        return path

    def test_rows_follow_qualified_cells_per_platform(self):
        cells = {("de25_nano", "fes.zx81"): {"archive": "/store/objects/a/core.fcore"},
                 ("de10_nano", "fes.pong"): {"archive": "/store/objects/b/core.fcore"},
                 ("de10_nano", "fes.sms"): {"archive": "/store/objects/c/core.fcore"},
                 ("de10_nano", "fes.menu"): {"archive": "/store/objects/d/core.fcore"}}
        spec, unlisted = nightly_catalog.nightly_spec(self.spec(), cells)
        self.assertEqual(spec["channel"], "nightly")
        self.assertEqual(spec["publisher_id"], "org.fes.official")
        rows = {(r.get("compatibility", {}).get("platform", "de10_nano"), r["core_id"]): r for r in spec["cores"]}
        # The DE10 ZX81 cell has no qualified object, so only its DE25 row ships.
        self.assertEqual(sorted(rows), [("de10_nano", "fes.pong"), ("de25_nano", "fes.zx81")])
        self.assertEqual(rows[("de25_nano", "fes.zx81")]["archive"], "/store/objects/a/core.fcore")
        # Spec metadata such as release scope carries over unchanged.
        self.assertEqual(rows[("de10_nano", "fes.pong")]["release_scope"], "held-back")
        # A qualified cell with no official row is reported, MENU excepted.
        self.assertEqual(unlisted, ["de10_nano/fes.sms"])

    def test_only_declared_firmware_reaches_the_nightly_spec(self):
        cells = {("de10_nano", "fes.zx81"): {"archive": "/a"},
                 ("de25_nano", "fes.zx81"): {"archive": "/b"}}
        spec, _ = nightly_catalog.nightly_spec(self.spec(), cells)
        self.assertNotIn("firmware", spec)
        path = self.spec(SPEC + """
[[firmware]]
dir = "staged-firmware/fes-open-zx81"
[[firmware]]
dir = "/store/extra"
""")
        spec, _ = nightly_catalog.nightly_spec(path, cells)
        # One object serves both board variants. The publisher reads a
        # temporary JSON file outside the distribution checkout.
        self.assertEqual(spec["firmware"], [
            {"dir": str(path.resolve().parent / "staged-firmware/fes-open-zx81")},
            {"dir": "/store/extra"}])

    def test_malformed_firmware_declarations_fail_before_path_resolution(self):
        cells = {("de10_nano", "fes.zx81"): {"archive": "/a"}}
        for declaration in ('firmware = {}', 'firmware = [2]', 'firmware = [{}]',
                            'firmware = [{dir=42}]', 'firmware = [{dir="  "}]'):
            with self.subTest(declaration=declaration), self.assertRaisesRegex(ValueError, "firmware"):
                nightly_catalog.nightly_spec(self.spec(declaration + "\n" + SPEC), cells)

    def test_icon_paths_resolve_against_the_official_spec(self):
        # The publisher reads the nightly spec from a temporary directory, so an
        # icon named relative to official.toml must reach it as an absolute path.
        path = self.spec(SPEC.replace('core_id = "fes.pong"', 'core_id = "fes.pong"\nicon = "../icons/pong.png"'))
        spec, _ = nightly_catalog.nightly_spec(path, {("de10_nano", "fes.pong"): {"archive": "/x"}})
        self.assertEqual(spec["cores"][0]["icon"], str(path.resolve().parent / "../icons/pong.png"))

    def test_core_option_files_follow_the_family_or_an_explicit_spec_path(self):
        path = self.spec()
        root = path.parent
        source = root / "sources/misteross/cores/fes-example/fes/options.json"
        source.parent.mkdir(parents=True)
        source.write_text("{}")
        (root / "config").mkdir()
        (root / "config/core-ownership.toml").write_text('[cores]\n"fes.pong" = ["cores/fes-example"]\n')
        cells = {("de10_nano", "fes.pong"): {"archive": "/x"}}
        with patch.object(nightly_catalog, "ROOT", root):
            spec, _ = nightly_catalog.nightly_spec(path, cells)
            self.assertEqual(spec["cores"][0]["options_file"], str(source))
            other = self.spec(SPEC.replace('core_id = "fes.pong"', 'core_id = "fes.pong"\noptions_file = "family/options.json"'))
            spec, _ = nightly_catalog.nightly_spec(other, cells)
            self.assertEqual(spec["cores"][0]["options_file"], str(other.resolve().parent / "family/options.json"))

    def test_refuses_other_publishers_and_empty_feeds(self):
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(SPEC.replace("org.fes.official", "org.example")), {})
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(), {("de10_nano", "fes.sms"): {"archive": "/x"}})

    def test_a_core_whose_recipe_was_deleted_is_left_out(self):
        with tempfile.TemporaryDirectory() as tmp:
            store = Path(tmp)
            (store / "state.json").write_text(json.dumps({"cells": {
                "de10-nano/fes.deleted": {"object": "a" * 64}, "de25-nano/fes.deleted": {"object": "b" * 64}}}))
            self.assertEqual(nightly_catalog.qualified_cells(store), {})
            # A pinned family has no recipe in this tree either; its cell is still checked.
            for cell in ("de10-nano/fes.zx81", "de25-nano/fes.family"):
                (store / "state.json").write_text(json.dumps({"cells": {
                    cell: {"object": "a" * 64, "native": {"repo": "r"}}}}))
                with self.subTest(cell=cell), self.assertRaisesRegex(ValueError, "missing or corrupt"):
                    nightly_catalog.qualified_cells(store)

    def test_de10_pc386_needs_a_kit_pass_and_restore_to_stage(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        store = Path(tmp.name)
        identity = "a" * 64
        obj = store / "objects" / identity
        obj.mkdir(parents=True)
        (store / "state.json").write_text(json.dumps({"cells": {"de10-nano/fes.pc386": {"object": identity, "native": {}}}}))
        request = {"board": "de10-nano", "core": "fes.pc386", "package_id": "p",
                   "prepared_sha256": "d", "main": "m",
                   "hil": {"check": nightly_catalog.nq.DE10_PC386_CHECK_PATH, "sha256": "f" * 64}}
        receipt = {"verdict": "PASS", "kit": "N/A", "restored": False, "hil_check_sha256": "f" * 64}
        (obj / "prepared.json").write_text(json.dumps({"archive": {"path": "core.fcore", "sha256": "s"}}))

        def candidate(_path, provenance, *, native=None):
            self.assertEqual(native, request.get("native"))
            provenance.update(package_id="p", prepared_sha256="d")

        with patch.object(nightly_catalog.nq, "tree_identity", return_value=identity), \
             patch.object(nightly_catalog.nq, "verify_evidence"), \
             patch.object(nightly_catalog, "candidate_arguments", side_effect=candidate):
            for kit, restored in (("N/A", False), ("A", False), ("TRWU8J8G", True)):
                receipt.update(kit=kit, restored=restored)
                (obj / "qualification.json").write_text(json.dumps(dict(request=request, receipt=receipt)))
                with self.subTest(kit=kit, restored=restored), self.assertRaisesRegex(
                        ValueError, "needs FreeDOS kit acceptance and verified restore"):
                    nightly_catalog.qualified_cells(store)
            receipt.update(kit="A", restored=True)
            (obj / "qualification.json").write_text(json.dumps(dict(request=request, receipt=receipt)))
            cells = nightly_catalog.qualified_cells(store)
            self.assertEqual(cells[("de10_nano", "fes.pc386")]["object"], identity)
            for value in (None, "e" * 64):
                receipt["hil_check_sha256"] = value
                (obj / "qualification.json").write_text(json.dumps(dict(request=request, receipt=receipt)))
                with self.subTest(checker=value), self.assertRaisesRegex(ValueError, "needs FreeDOS"):
                    nightly_catalog.qualified_cells(store)


class KitSoftwareHistoryTest(unittest.TestCase):
    """kit-software keeps each promoted baseline bundle; stage reads the newest."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.history = self.work / "history"

    def promote(self, name, data, promoted_at, state="PROMOTED"):
        build = self.work / name / "build"
        (build / "ks").mkdir(parents=True)
        (build / "ks/bundle.tar").write_bytes(data)
        bundle_id = hashlib.sha256(name.encode()).hexdigest()
        tx = self.work / name / "tx"
        tx.mkdir()
        (tx / "transaction.json").write_text(json.dumps(dict(
            state=state, build_dir=str(build),
            candidate=dict(bundle=bundle_id, bundle_sha256=hashlib.sha256(data).hexdigest()))))
        current = self.work / name / "current.json"
        current.write_text(json.dumps(dict(
            baseline_transaction=str(tx), kit_sw=bundle_id, promoted_at=promoted_at,
            host_commit="a" * 40, image_good="b" * 64)))
        return current, bundle_id

    def test_keeps_each_promoted_bundle_once(self):
        current, bundle_id = self.promote("one", b"bundle-one", "2026-12-08T16:46:19.972214+02:00")
        added = nightly_catalog.add_kit_software(current, self.history)
        self.assertEqual(added, dict(added=True, id=bundle_id, published_at="2026-12-08T14:46:19Z"))
        self.assertEqual((self.history / f"{bundle_id}.tar").read_bytes(), b"bundle-one")
        self.assertFalse(nightly_catalog.add_kit_software(current, self.history)["added"])
        rows = nightly_catalog.kit_software_rows(self.history)
        self.assertEqual(rows, [dict(id=bundle_id, platform="de10-nano", bundle=str(self.history / f"{bundle_id}.tar"),
                                     published_at="2026-12-08T14:46:19Z")])

    def test_refuses_an_unpromoted_or_altered_bundle(self):
        current, _ = self.promote("rolled-back", b"x", "2026-12-08T10:00:00+00:00", state="SMOKING")
        with self.assertRaises(ValueError):
            nightly_catalog.add_kit_software(current, self.history)
        current, bundle_id = self.promote("altered", b"y", "2026-12-08T10:00:00+00:00")
        (self.work / "altered/build/ks/bundle.tar").write_bytes(b"z")
        with self.assertRaises(ValueError):
            nightly_catalog.add_kit_software(current, self.history)
        self.assertFalse((self.history / f"{bundle_id}.tar").exists())

    def test_stage_lists_only_the_newest(self):
        ids = []
        for day in range(1, 13):
            current, bundle_id = self.promote(f"b{day}", f"b{day}".encode(), f"2026-12-{day:02d}T10:00:00+00:00")
            nightly_catalog.add_kit_software(current, self.history)
            ids.append(bundle_id)
        rows = nightly_catalog.kit_software_rows(self.history)
        self.assertEqual([r["id"] for r in rows], ids[-nightly_catalog.KIT_SOFTWARE_KEEP:])
        bundle = self.history / f"{ids[-1]}.tar"
        bundle.chmod(0o644)
        bundle.write_bytes(b"corrupt")
        with self.assertRaises(ValueError):
            nightly_catalog.kit_software_rows(self.history)


    def test_a_tested_de25_bundle_needs_its_own_passing_record(self):
        bundle, evidence = self.work / "bundle.tar", self.work / "evidence.json"
        bundle.write_bytes(b"de25")
        record = dict(result="PASS", platform="de25-nano", bundle_id="d" * 64,
                      bundle_sha256=hashlib.sha256(b"de25").hexdigest())
        for change in (dict(result="FAIL"), dict(bundle_sha256="0" * 64), dict(platform="pc")):
            evidence.write_text(json.dumps(record | change))
            with self.subTest(change=change), self.assertRaises(ValueError):
                nightly_catalog.add_tested_bundle(bundle, evidence, self.history)
        evidence.write_text(json.dumps(record))
        nightly_catalog.add_tested_bundle(bundle, evidence, self.history, "2026-12-01T00:00:00Z")
        # DE10 promotions do not push the DE25 bundle out.
        for day in range(2, 14):
            current, _ = self.promote(f"b{day}", f"b{day}".encode(), f"2026-12-{day:02d}T10:00:00+00:00")
            nightly_catalog.add_kit_software(current, self.history)
        rows = nightly_catalog.kit_software_rows(self.history)
        self.assertEqual(len(rows), nightly_catalog.KIT_SOFTWARE_KEEP + 1)
        self.assertEqual((rows[-1]["platform"], rows[-1]["id"]), ("de25-nano", "d" * 64))


class LiveChannelTest(unittest.TestCase):
    """stage starts from the live channel and refuses to lose one of its rows."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name) / "catalog-v2"
        self.work.mkdir()
        self.history = self.work / "history"
        self.live = self.work / "live"
        self.url = self.live.as_uri()
        image = self.blob(b"image")
        descriptor = self.blob(json.dumps(dict(fes_revision="c" * 40, payload=dict(
            kind="appliance-rootfs", url=image["url"], sha256=image["sha256"], size=5))).encode())
        self.index = dict(
            schema_version=2,
            cores=[self.core("de10_nano", "fes.zx81", "old"), self.core("de25_nano", "mister.snes", "hand")],
            kit_software=[dict(self.blob(b"de25 bundle"), id="d" * 64, platform="de25-nano", version="0.2.0",
                               published_at="2026-12-24T00:00:00Z", release_notes="notes")],
            os_images=[dict(descriptor, id="de25-nano.linux-0.2.0", platform="de25-nano.linux", version="0.2.0",
                            published_at="2026-12-21T00:00:00Z")])

    def blob(self, data):
        sha = hashlib.sha256(data).hexdigest()
        path = self.live / "blobs" / sha
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
        return dict(url=f"blobs/{sha}", sha256=sha, size=len(data))

    @staticmethod
    def core(platform, core_id, package):
        return dict(core_id=core_id, compatibility=dict(platform=platform),
                    artifact=dict(sha256=package, package_id=package))

    def stage(self, cells, drop=(), *, firmware=(), omit_firmware=False):
        """Run stage with a stand-in for the Go publisher."""
        for name in nightly_catalog.CHANNEL_KEY_FILES:
            (self.work / name).touch()
        spec_file = self.work / "official.toml"
        spec_file.write_text('publisher_id = "org.fes.official"\n' + "".join(
            f'[[cores]]\ncore_id = "{c}"\n[cores.compatibility]\nplatform = "{p}"\n' for p, c in cells)
            + "".join(f'[[firmware]]\ndir = "{path}"\n' for path in firmware))
        staged = {}

        def publisher(args, _bin):
            if args[0] == "publish":
                spec = json.loads(Path(args[args.index("--spec") + 1]).read_text())
                staged.update(
                    cores=[self.core(r["compatibility"]["platform"], r["core_id"], "new") for r in spec["cores"]],
                    kit_software=[dict(r, version="v") for r in spec["kit_software"]],
                    os_images=[dict(r, platform=r["id"].rsplit("-", 1)[0], version="v") for r in spec["os_images"]])
                if spec.get("firmware") and not omit_firmware:
                    staged["firmware"] = [json.loads((Path(f["dir"]) / "manifest.json").read_text())
                                          for f in spec["firmware"]]
                output = Path(args[args.index("--output") + 1])
                (self.work / "generation").mkdir()
                output.symlink_to(self.work / "generation")
                return {}
            return dict(index=staged, index_sha256="i", channel_key=dict(serial=1, public_key_hex="k"),
                        blobs_checked=1)

        with patch.object(nightly_catalog, "qualified_cells", return_value={
                cell: dict(archive="/x", main="m", object="o") for cell in cells}), \
             patch.object(nightly_catalog, "port_rows", return_value=[]), \
             patch.object(nightly_catalog, "read_live", return_value=self.index), \
             patch.object(nightly_catalog, "publisher", side_effect=publisher):
            return nightly_catalog.stage(self.work, spec_file, self.work / "key", self.work, "pub",
                                         self.work / "feed", live=self.url, history=self.history, drop=drop)

    def test_live_kit_software_and_images_are_kept_and_staged(self):
        result = self.stage([("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")])
        self.assertEqual([k["id"] for k in result["kit_software"]], ["d" * 64])
        self.assertEqual([i["id"] for i in result["os_images"]], ["de25-nano.linux-0.2.0"])
        self.assertEqual((self.history / "kit-software" / f"{'d' * 64}.tar").read_bytes(), b"de25 bundle")
        self.assertEqual(nightly_catalog.kit_software_rows(self.history / "kit-software")[0]["release_notes"], "notes")
        self.assertEqual(result["replaced"], [
            dict(row="cores/de10_nano/fes.zx81", live="old", staged="new"),
            dict(row="cores/de25_nano/mister.snes", live="hand", staged="new")])
        # A second run finds both already kept.
        before = (self.history / "os-images/entries.json").read_bytes()
        nightly_catalog.keep_live(self.index, self.url, self.history)
        self.assertEqual((self.history / "os-images/entries.json").read_bytes(), before)

    def test_stage_reports_verified_firmware_once_for_both_boards(self):
        folder = self.work / "staged" / "fes-open-c64"
        folder.mkdir(parents=True)
        record = dict(id="fes-open-c64", core_id="fes.c64", version="1.0", sha256="d" * 64)
        (folder / "manifest.json").write_text(json.dumps(record))
        cells = [("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes"),
                 ("de10_nano", "fes.c64"), ("de25_nano", "fes.c64")]
        result = self.stage(cells, firmware=["staged/fes-open-c64"])
        self.assertEqual(result["firmware"], [record])

    def declared(self, name):
        """A family of this checkout that declares one firmware object."""
        return patch.object(nightly_catalog.bundled_firmware, "family_firmware", return_value=[dict(id=name)])

    def test_build_only_declared_firmware_in_private_stage(self):
        pin = "b" * 40
        (self.work.parent / "fes.toml").write_text(f'commit = "{pin}"\n')
        # A previous build in the distribution checkout must never be signed.
        folder = self.work / "generated-firmware/fes-xt-bios"
        folder.mkdir(parents=True)
        (folder / "manifest.json").write_text("stale")
        record = dict(id="fes-xt-bios", core_id="fes.pcxt-dos", version="1.00", sha256="d" * 64)

        def build(output, *, root, commit, firmware):
            self.assertEqual((root, commit), (nightly_catalog.ROOT, pin))
            self.assertEqual([f["id"] for f in firmware], ["fes-xt-bios"])
            self.assertFalse(output.is_relative_to(self.work / "generated-firmware"))
            directory = output / record["id"]
            directory.mkdir(parents=True)
            (directory / "manifest.json").write_text(json.dumps(record))
            return [record]

        cells = [("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes"),
                 ("de10_nano", "fes.pcxt-dos"), ("de25_nano", "fes.pcxt-dos")]
        with self.declared("fes-xt-bios"), \
                patch.object(nightly_catalog.bundled_firmware, "stage_catalog", side_effect=build) as builder, \
                patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 0, stdout=pin+"\n")):
            result = self.stage(cells, firmware=["generated-firmware/fes-xt-bios"])
        builder.assert_called_once()
        self.assertEqual(result["firmware"], [record])
        self.assertFalse(builder.call_args.args[0].exists())
        self.assertEqual((folder / "manifest.json").read_text(), "stale")

    def test_builds_a_pinned_familys_firmware_in_its_assembled_tree(self):
        pin = "b" * 40
        (self.work.parent / "fes.toml").write_text(f'commit = "{pin}"\n')
        record = dict(id="fes-open-demo", core_id="fes.zx81", version="1.0", sha256="d" * 64)
        native = nightly_catalog.cores.Native("demo", "https://github.com/fes-system/fes-demo", "a" * 40)
        roots = []

        def assemble(fes, repo, commit, output):
            self.assertEqual((fes, repo, commit), (nightly_catalog.ROOT, native.repo, native.commit))
            roots.append(output)
            return dict(assembled_commit="c" * 40)

        def build(output, *, root, commit, firmware):
            self.assertEqual(([root], commit, firmware), (roots, "c" * 40, [record]))
            (output / record["id"]).mkdir(parents=True)
            (output / record["id"] / "manifest.json").write_text(json.dumps(record))
            return [record]

        cells = [("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")]
        import native_core
        with self.declared("fes-xt-bios"), \
                patch.object(nightly_catalog, "family_firmware", return_value=[(native, dict(record, id="fes-xt-bios"))]), \
                self.assertRaisesRegex(ValueError, "two declarations"):
            self.stage(cells, firmware=["generated-firmware/fes-xt-bios"])
        with patch.object(nightly_catalog, "family_firmware", return_value=[(native, record)]), \
                patch.object(native_core, "assemble", side_effect=assemble), \
                patch.object(nightly_catalog.bundled_firmware, "stage_catalog", side_effect=build), \
                patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 0, stdout=pin+"\n")):
            result = self.stage(cells, firmware=["generated-firmware/fes-open-demo"])
        self.assertEqual(result["firmware"], [record])

    def test_reject_bad_generated_firmware_before_signing(self):
        cells = [("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")]
        (self.work.parent / "fes.toml").write_text('commit = "wrong"\n')
        known = "generated-firmware/fes-xt-bios"
        for paths, problem in (([known], "pinned FES checkout"), ([known, known], "duplicate"),
                               (["generated-firmware/unknown"], "unknown"), ([known+"/other"], "unknown")):
            with self.subTest(paths=paths), self.declared("fes-xt-bios"), self.assertRaisesRegex(ValueError, problem):
                self.stage(cells, firmware=paths)
            self.assertFalse((self.work / "feed").is_symlink())
            self.assertFalse(self.history.exists())

    def test_refuses_a_feed_missing_the_first_declared_firmware(self):
        with self.assertRaisesRegex(ValueError, "firmware"):
            self.stage([("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")],
                       firmware=["staged/fes-open-zx81"], omit_firmware=True)
        self.assertFalse((self.work / "feed").is_symlink())
        self.assertFalse((self.work / "generation").exists())

    def test_live_firmware_requires_explicit_removal(self):
        self.index["firmware"] = [dict(id="fes-open-zx81", core_id="fes.zx81")]
        cells = [("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")]
        with self.assertRaisesRegex(ValueError, "firmware/fes-open-zx81"):
            self.stage(cells)
        result = self.stage(cells, drop=["firmware/fes-open-zx81"])
        self.assertNotIn("firmware", result)

    def test_refuses_to_lose_a_live_core_and_leaves_no_feed(self):
        with self.assertRaisesRegex(ValueError, "cores/de25_nano/mister.snes"):
            self.stage([("de10_nano", "fes.zx81")])
        self.assertFalse((self.work / "feed").is_symlink())
        self.assertFalse((self.work / "generation").exists())

    def test_drop_removes_a_row_for_good(self):
        with self.assertRaisesRegex(ValueError, "does not list"):
            self.stage([("de10_nano", "fes.zx81")], drop=["cores/de25_nano/typo"])
        bundle = "kit_software/de25-nano/" + "d" * 64
        # The dropped core has a qualified cell, and is left out all the same.
        result = self.stage([("de10_nano", "fes.zx81"), ("de25_nano", "mister.snes")],
                            drop=["cores/de25_nano/mister.snes", bundle])
        self.assertEqual([c["core_id"] for c in result["cores"]], ["fes.zx81"])
        self.assertEqual(result["kit_software"], [])
        # Later feeds do not bring it back from history.
        self.assertEqual(nightly_catalog.kit_software_rows(self.history / "kit-software"), [])

    def test_a_corrupt_live_blob_is_not_kept(self):
        (self.live / self.index["kit_software"][0]["url"]).write_bytes(b"other")
        with self.assertRaisesRegex(ValueError, "SHA-256"):
            nightly_catalog.keep_live(self.index, self.url, self.history)
        self.assertEqual(list((self.history / "kit-software").iterdir()), [])

    def test_an_image_kept_before_publication_is_not_kept_twice(self):
        images = self.history / "os-images"
        images.mkdir(parents=True)
        entry = dict(platform="de25-nano.linux", version="0.2.0", descriptor="mine.json",
                     image_sha256=hashlib.sha256(b"image").hexdigest())
        nightly_catalog.write_entries(images, "entries.json", [entry])
        nightly_catalog.keep_live(self.index, self.url, self.history)
        self.assertEqual(nightly_catalog.read_entries(images, "entries.json"), [entry])
        nightly_catalog.write_entries(images, "entries.json", [dict(entry, image_sha256="0" * 64)])
        with self.assertRaisesRegex(ValueError, "not the image kept"):
            nightly_catalog.keep_live(self.index, self.url, self.history)

    def test_only_a_full_history_ages_a_row_out(self):
        def index(days):
            return dict(kit_software=[dict(id=f"b{d}", platform="de10-nano", published_at=f"2026-12-{d:02d}T00:00:00Z")
                                      for d in days])
        nightly_catalog.check_live_rows(index(range(1, 11)), index(range(2, 12)))
        with self.assertRaisesRegex(ValueError, "kit_software/de10-nano/b1"):
            nightly_catalog.check_live_rows(index(range(1, 11)), index(range(2, 11)))


class OSImageHistoryTest(unittest.TestCase):
    """os-image keeps kit-tested images; stage lists the newest per platform."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.history = self.work / "history"

    def image(self, platform, version, data):
        kind = "dualboot-fit" if platform.endswith(".fesos") else "appliance-rootfs"
        payload = self.work / f"{platform}-{version}.bin"
        payload.write_bytes(data)
        descriptor = self.work / f"{platform}-{version}.json"
        descriptor.write_text(json.dumps(dict(
            format="fes.os-image", format_version="1.0", platform=platform, version=version,
            fes_revision="c" * 40, payload=dict(kind=kind, url="", sha256=hashlib.sha256(data).hexdigest(),
                                                size=len(data)))))
        self.evidence = self.work / f"{platform}-{version}.evidence.json"
        self.evidence.write_text(json.dumps(dict(result="PASS", platform=platform,
                                                 image_sha256=hashlib.sha256(data).hexdigest())))
        return descriptor, payload

    def test_keeps_each_image_once_and_lists_the_newest(self):
        for day in range(1, 6):
            for platform in ("de10-nano.linux", "de25-nano.fesos"):
                d, p = self.image(platform, f"2026.12.0{day}", f"{platform}{day}".encode())
                added = nightly_catalog.add_os_image(d, p, self.evidence, self.history,
                                                     published_at=f"2026-12-0{day}T00:00:00Z")
                self.assertTrue(added["added"])
        self.assertFalse(nightly_catalog.add_os_image(d, p, self.evidence, self.history)["added"])
        rows = nightly_catalog.os_image_rows(self.history)
        self.assertEqual([r["id"] for r in rows], [
            "de10-nano.linux-2026.12.03", "de10-nano.linux-2026.12.04", "de10-nano.linux-2026.12.05",
            "de25-nano.fesos-2026.12.03", "de25-nano.fesos-2026.12.04", "de25-nano.fesos-2026.12.05"])
        self.assertTrue(rows[-1]["payload"].endswith(".itb"))
        self.assertEqual(Path(rows[-1]["payload"]).read_bytes(), b"de25-nano.fesos5")
        payload = Path(rows[0]["payload"])
        payload.chmod(0o644)
        payload.write_bytes(b"corrupt")
        with self.assertRaises(ValueError):
            nightly_catalog.os_image_rows(self.history)

    def test_refuses_a_payload_that_is_not_the_descriptors(self):
        d, p = self.image("de10-nano.linux", "2026.12.01", b"image")
        p.write_bytes(b"other")
        with self.assertRaises(ValueError):
            nightly_catalog.add_os_image(d, p, self.evidence, self.history)
        p.write_bytes(b"IMAGE")
        with self.assertRaises(ValueError):
            nightly_catalog.add_os_image(d, p, self.evidence, self.history)
        d.write_text(json.dumps(dict(format="fes.os-image", platform="pc.linux")))
        with self.assertRaises(ValueError):
            nightly_catalog.add_os_image(d, p, self.evidence, self.history)

    def test_refuses_evidence_that_is_not_a_pass_of_this_image(self):
        d, p = self.image("de10-nano.linux", "2026.12.01", b"image")
        for record in (dict(result="FAIL", platform="de10-nano.linux", image_sha256=hashlib.sha256(b"image").hexdigest()),
                       dict(result="PASS", platform="de10-nano.linux", image_sha256="0" * 64),
                       dict(result="PASS", platform="de25-nano.linux", image_sha256=hashlib.sha256(b"image").hexdigest())):
            self.evidence.write_text(json.dumps(record))
            with self.assertRaises(ValueError):
                nightly_catalog.add_os_image(d, p, self.evidence, self.history)
        self.assertFalse((self.history / "entries.json").exists())

    def test_refuses_a_second_image_under_the_same_version(self):
        d, p = self.image("de10-nano.linux", "2026.12.01", b"image")
        nightly_catalog.add_os_image(d, p, self.evidence, self.history)
        d, p = self.image("de10-nano.linux", "2026.12.01", b"rebuilt")
        with self.assertRaises(ValueError):
            nightly_catalog.add_os_image(d, p, self.evidence, self.history)


GNU_MV = subprocess.run(["mv", "--version"], capture_output=True).returncode == 0


class SoftwareOrderTest(unittest.TestCase):
    """check_software_order against a small repository with a side branch."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        patcher = patch.object(nightly_catalog, "ROOT", self.root)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.git("init", "-q")
        self.old, self.new = self.commit("old"), self.commit("new")
        self.git("checkout", "-q", "-b", "side", self.old)
        self.side = self.commit("side")

    def git(self, *args):
        return nightly_catalog.subprocess.run(
            ["git", "-C", str(self.root), "-c", "user.name=t", "-c", "user.email=t@example.invalid",
             "-c", "commit.gpgsign=false", *args],
            check=True, stdout=nightly_catalog.subprocess.PIPE, text=True).stdout.strip()

    def commit(self, message):
        self.git("commit", "-q", "--allow-empty", "-m", message)
        return self.git("rev-parse", "HEAD")

    def row(self, commit, day, platform="de25-nano"):
        return dict(id=commit, platform=platform, version=f"de25-hilq-{commit[:12]}",
                    published_at=f"2026-12-{day:02}T00:00:00Z")

    def check(self, live, *new):
        nightly_catalog.check_software_order(dict(kit_software=live), dict(kit_software=[*live, *new]))

    def test_newer_code_may_follow(self):
        self.check([self.row(self.old, 1)], self.row(self.new, 2))

    def test_refuses_code_that_lacks_a_live_row(self):
        for commit in (self.old, self.side):
            with self.assertRaisesRegex(ValueError, "lacks code of the live"):
                self.check([self.row(self.new, 1)], self.row(commit, 2))

    def test_compares_publication_times_not_their_text(self):
        for later in ("2026-12-01T00:00:00.500Z", "2026-11-30T23:30:00-01:00"):
            with self.assertRaisesRegex(ValueError, "lacks code of the live"):
                self.check([self.row(self.new, 1)], dict(self.row(self.old, 1), published_at=later))

    def test_the_other_board_and_an_older_date_do_not_matter(self):
        self.check([self.row(self.new, 1, "de10-nano")], self.row(self.old, 2))
        self.check([self.row(self.new, 2)], self.row(self.old, 1))

    def test_rows_already_live_are_not_judged_again(self):
        self.check([self.row(self.new, 1), self.row(self.side, 2)])

    def test_refuses_a_row_whose_commit_is_unknown(self):
        with self.assertRaisesRegex(ValueError, "names no fes commit"):
            self.check([self.row(self.old, 1)], dict(self.row(self.new, 2), version="nightly"))
        with self.assertRaisesRegex(ValueError, "not in this checkout"):
            self.check([self.row(self.old, 1)], self.row("f" * 40, 2))


@unittest.skipUnless(GNU_MV, "the origin's switch uses GNU mv -T")
class UploadTest(unittest.TestCase):
    """upload() run against a local directory standing in for the origin."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.origin = self.work / "origin"
        (self.origin / "v2").mkdir(parents=True)
        (self.origin / "generations").mkdir()
        real_run = subprocess.run

        def local(command, **kwargs):
            if command[0] == "ssh":
                return real_run(["bash", "-c", " ".join(command[2:])], **kwargs)
            return real_run([part.removeprefix("origin-host:") for part in command], **kwargs)
        patcher = patch.object(nightly_catalog.subprocess, "run", side_effect=local)
        patcher.start()
        self.addCleanup(patcher.stop)

    def feed(self, name, blobs, cores=("fes.pong",)):
        feed = self.work / name
        (feed / "blobs").mkdir(parents=True)
        for blob, data in blobs.items():
            (feed / "blobs" / blob).write_text(data)
        for file in ("index.json", "index.json.sig", "channel-key.json", "channel-key.json.sig"):
            (feed / file).write_text(json.dumps(dict(cores=[dict(core_id=c) for c in cores], feed=name)))
            # As if staged under umask 077.
            (feed / file).chmod(0o600)
        return feed

    def test_new_generation_keeps_previous_blobs(self):
        first = nightly_catalog.upload(self.feed("one", {"a": "A1", "b": "B"}), "origin-host", str(self.origin))
        second = nightly_catalog.upload(self.feed("two", {"a": "A2", "c": "C"}), "origin-host", str(self.origin))
        self.assertIsNone(first["previous"])
        live = (self.origin / "v2" / "nightly").resolve()
        self.assertEqual(live.name, second["generation"])
        self.assertEqual(json.loads((live / "index.json").read_text())["feed"], "two")
        blobs = {p.name: p.read_text() for p in (live / "blobs").iterdir()}
        # b survives for kits still on the first index; the new a is not overwritten.
        self.assertEqual(blobs, {"a": "A2", "b": "B", "c": "C"})
        old = self.origin / "generations" / first["generation"] / "blobs"
        self.assertEqual((old / "a").read_text(), "A1")
        # Every upload, not only the first, leaves the certificate world-readable.
        self.assertEqual((live / "channel-key.json").stat().st_mode & 0o777, 0o644)

    def test_refuses_a_feed_the_channel_has_moved_past(self):
        first = nightly_catalog.upload(self.feed("one", {}, ("fes.pong", "mister.snes")), "origin-host",
                                       str(self.origin))
        feed = self.feed("two", {})
        with self.assertRaisesRegex(ValueError, "cores/mister.snes"):
            nightly_catalog.upload(feed, "origin-host", str(self.origin))
        self.assertEqual((self.origin / "v2/nightly").resolve().name, first["generation"])
        nightly_catalog.upload(feed, "origin-host", str(self.origin), ["cores/mister.snes"])
        self.assertNotEqual((self.origin / "v2/nightly").resolve().name, first["generation"])


    def test_refuses_to_lose_a_live_core_setting(self):
        def feed(name, package, settings, signed=True):
            path = self.feed(name, {})
            index = dict(cores=[dict(core_id="fes.zx81", artifact=dict(package_id=package))], feed=name)
            (path / "index.json").write_text(json.dumps(index))
            if settings:
                (path / "core-options.json").write_text(json.dumps(
                    dict(packages=[dict(core_id="fes.zx81", package_id=package, options={})])))
                if signed:
                    (path / "core-options.json.sig").write_text("signature")
            return path

        def upload(path):
            return nightly_catalog.upload(path, "origin-host", str(self.origin))["generation"]

        live = self.origin / "v2/nightly"
        upload(feed("before settings", "p1", settings=False))
        first = upload(feed("settings", "p1", settings=True))
        with self.assertRaisesRegex(ValueError, "fes.zx81"):
            upload(feed("lost", "p1", settings=False))
        with self.assertRaisesRegex(FileNotFoundError, "core-options.json.sig"):
            upload(feed("unsigned", "p1", settings=True, signed=False))
        self.assertEqual(live.resolve().name, first)
        upload(feed("kept", "p1", settings=True))
        self.assertTrue((live / "core-options.json.sig").is_file())
        # A new package of the core brings its own settings, or none.
        upload(feed("new package", "p2", settings=False))

    def test_a_feed_with_a_limit_deletes_its_own_oldest_generations(self):
        def blob(digit):
            return f"blobs/sha256/{digit * 2}/{digit * 64}.fcore"

        def upload(number):
            feed = self.feed(f"feed {number}", {})
            (feed / blob(str(number))).parent.mkdir(parents=True)
            (feed / blob(str(number))).write_text(str(number))
            (feed / "index.json").write_text(json.dumps(dict(
                cores=[dict(core_id="fes.pong", artifact=dict(url=blob(str(number))))], feed=number)))
            os.utime(feed, (number, number))
            return nightly_catalog.upload(feed, "origin-host", str(self.origin), name="experimental-cores",
                                          keep=3)["generation"]

        nightly = nightly_catalog.upload(self.feed("nightly", {}), "origin-host", str(self.origin))["generation"]
        made = [upload(number) for number in range(1, 6)]
        self.assertEqual({p.name for p in (self.origin / "generations").iterdir()}, {nightly, *made[-3:]})
        live = self.origin / "v2/experimental-cores"
        self.assertEqual(live.resolve().name, made[-1])
        self.assertEqual((self.origin / "v2/nightly").resolve().name, nightly)
        # A kit that still holds the replaced index finds its archives; older ones are gone.
        self.assertEqual({p.read_text() for p in live.rglob("*.fcore")}, {"4", "5"})


if __name__ == "__main__":
    unittest.main()
