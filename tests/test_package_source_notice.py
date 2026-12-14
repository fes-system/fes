"""The optional [source] notice in a sealed DE25 package manifest (ADR 0011)."""
import hashlib
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "sources/misteross"))
from boards.de25nano.package import core_package  # noqa: E402

PAYLOAD = b"\x5a" * 4096


def fields(source=None):
    root = {
        "format": 2,
        "core": {"id": "mister.nes", "name": "NES", "description": "MiSTer NES port", "version": "1.0.0"},
        "target": {"platform": "de25_nano", "device": "A5EB013BB23BE4SCS",
                   "programming_profile": "de25-mister-shell-v1"},
        "payload": {"file": "core.rbf", "size": len(PAYLOAD), "sha256": hashlib.sha256(PAYLOAD).hexdigest()},
        "abi": {"id": "fes.application", "major": 1, "minor": 0},
        "interfaces": [{"id": "fes.mister-shell", "major": 1, "minor": 0, "required": True}],
        "build": {"id": "0" * 31 + "1", "repository": "https://github.com/fes-system/fes", "revision": "c" * 40,
                  "recipe_sha256": "d" * 64, "toolchain": "Quartus Pro 26.3"},
    }
    if source is not None:
        root["source"] = source
    return root


def source(**changes):
    value = {"license": "(BSD-3-Clause AND GPL-3.0-or-later) AND GPL-3.0-or-later",
             "repository": "https://github.com/fes-system/NES_MiSTer", "revision": "a" * 40,
             "upstream_repository": "https://github.com/MiSTer-devel/NES_MiSTer", "upstream_revision": "b" * 40,
             "notice": "Copyright (c) 2001-2002 Daniel Wallner\n\tRedistributions in synthesized form must reproduce"}
    value.update(changes)
    return {k: v for k, v in value.items() if v is not None}


class SourceNoticeTest(unittest.TestCase):
    def test_round_trip_and_absent_by_default(self):
        manifest = core_package.encode_manifest(fields(source()))
        self.assertIn(b'\n[source]\nlicense = "(BSD-3-Clause', manifest)
        self.assertIn(b'notice = "Copyright (c) 2001-2002 Daniel Wallner\\n\\tRedistributions', manifest)
        self.assertEqual(core_package._decode_manifest(manifest, PAYLOAD)["source"], source())
        self.assertNotIn(b"[source]", core_package.encode_manifest(fields()))

    def test_rejections(self):
        for bad in (source(license=""), source(repository="http://github.com/x/y"), source(revision="abc"),
                    source(upstream_revision=None), source(notice=""), source(notice="x" * (48 * 1024 + 1)),
                    source(notice="bell\a"), {**source(), "branch": "fes"}):
            with self.assertRaises(core_package.PackageError, msg=str(bad)[:80]):
                core_package.encode_manifest(fields(bad))


if __name__ == "__main__":
    unittest.main()
