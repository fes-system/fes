import hashlib
import json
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
            spec, _ = nightly_catalog.nightly_spec(path, cells, core_options=True)
            self.assertEqual(spec["cores"][0]["options_file"], str(source))
            other = self.spec(SPEC.replace('core_id = "fes.pong"', 'core_id = "fes.pong"\noptions_file = "family/options.json"'))
            spec, _ = nightly_catalog.nightly_spec(other, cells, core_options=True)
            self.assertEqual(spec["cores"][0]["options_file"], str(other.resolve().parent / "family/options.json"))
            for source_spec in (path, other):
                spec, _ = nightly_catalog.nightly_spec(source_spec, cells)
                self.assertNotIn("options_file", spec["cores"][0])

    def test_stage_core_options_requires_explicit_opt_in(self):
        path = self.spec(SPEC.replace('core_id = "fes.pong"', 'core_id = "fes.pong"\noptions_file = "family/options.json"'))
        for filename in nightly_catalog.CHANNEL_KEY_FILES:
            (path.parent / filename).touch()
        cells = {("de10_nano", "fes.pong"): {"archive": "/fixture"}}

        def inspect_spec(args, publisher_bin):
            self.assertEqual(args[0], "publish")
            spec = json.loads(Path(args[args.index("--spec") + 1]).read_text())
            self.assertEqual("options_file" in spec["cores"][0], enabled)
            raise StopIteration  # inspected the actual staged spec, no signing or upload

        args = ["nightly_catalog.py", "stage", "--store", ".", "--key", "fixture", "--spec", str(path),
                "--channel-key", str(path.parent), "--root-pubkey", "fixture", "--output", str(path.parent / "feed")]
        for enabled in (False, True):
            with self.subTest(enabled=enabled), patch.object(sys, "argv", args + (["--core-options"] if enabled else [])), \
                 patch.object(nightly_catalog, "qualified_cells", return_value=cells), \
                 patch.object(nightly_catalog, "port_rows", return_value=[]), \
                 patch.object(nightly_catalog, "publisher", side_effect=inspect_spec), self.assertRaises(StopIteration):
                nightly_catalog.main()

    def test_refuses_other_publishers_and_empty_feeds(self):
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(SPEC.replace("org.fes.official", "org.example")), {})
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(), {("de10_nano", "fes.sms"): {"archive": "/x"}})

    def test_de10_pc386_needs_a_kit_pass_and_restore_to_stage(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        store = Path(tmp.name)
        identity = "a" * 64
        obj = store / "objects" / identity
        obj.mkdir(parents=True)
        (store / "state.json").write_text(json.dumps({"cells": {"de10-nano/fes.pc386": {"object": identity}}}))
        request = {"board": "de10-nano", "core": "fes.pc386", "package_id": "p",
                   "prepared_sha256": "d", "main": "m",
                   "hil": {"check": nightly_catalog.nq.DE10_PC386_CHECK_PATH, "sha256": "f" * 64}}
        receipt = {"verdict": "PASS", "kit": "N/A", "restored": False, "hil_check_sha256": "f" * 64}
        (obj / "prepared.json").write_text(json.dumps({"archive": {"path": "core.fcore", "sha256": "s"}}))

        def candidate(_path, provenance):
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
        self.assertEqual(rows, [dict(id=bundle_id, bundle=str(self.history / f"{bundle_id}.tar"),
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

    def feed(self, name, blobs):
        feed = self.work / name
        (feed / "blobs").mkdir(parents=True)
        for blob, data in blobs.items():
            (feed / "blobs" / blob).write_text(data)
        for file in ("index.json", "index.json.sig", "channel-key.json", "channel-key.json.sig"):
            (feed / file).write_text(name + file)
            # As if staged under umask 077.
            (feed / file).chmod(0o600)
        return feed

    def test_new_generation_keeps_previous_blobs(self):
        first = nightly_catalog.upload(self.feed("one", {"a": "A1", "b": "B"}), "origin-host", str(self.origin))
        second = nightly_catalog.upload(self.feed("two", {"a": "A2", "c": "C"}), "origin-host", str(self.origin))
        self.assertIsNone(first["previous"])
        live = (self.origin / "v2" / "nightly").resolve()
        self.assertEqual(live.name, second["generation"])
        self.assertEqual((live / "index.json").read_text(), "twoindex.json")
        blobs = {p.name: p.read_text() for p in (live / "blobs").iterdir()}
        # b survives for kits still on the first index; the new a is not overwritten.
        self.assertEqual(blobs, {"a": "A2", "b": "B", "c": "C"})
        old = self.origin / "generations" / first["generation"] / "blobs"
        self.assertEqual((old / "a").read_text(), "A1")
        # Every upload, not only the first, leaves the certificate world-readable.
        self.assertEqual((live / "channel-key.json").stat().st_mode & 0o777, 0o644)


if __name__ == "__main__":
    unittest.main()
