"""The games the DE25 kit tests play are staged whole or not at all."""
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock
import zipfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/powerboat"))
import de25_hil_games as hil_games  # noqa: E402


class GamesTest(unittest.TestCase):
    def test_every_game_has_steps_and_a_step_finds_each_file(self):
        steps = json.loads((ROOT / "config/de25-conformance.json").read_text())["cores"]
        for core, entry in hil_games.load()["cores"].items():
            args = [a for s in steps[core]["steps"] for a in s.get("cli", [])]
            imported = [a[5:] for a in args if a.startswith("game:")]
            self.assertEqual(imported, [] if "system" in entry else [f["to"] for f in entry["files"]], core)
            self.assertEqual("scan" in args, "system" in entry, core)

    def test_stage(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            games, bios = root / "games", root / "bios"
            games.mkdir()
            bios.mkdir()
            (games / "a.zip").write_bytes(b"set")
            with zipfile.ZipFile(games / "b.zip", "w") as archive:
                archive.writestr("inner.md", b"rom")
            mra = dict(repo="R", commit="1" * 40, path="releases/A game.mra", sha256=hashlib.sha256(b"<mra/>").hexdigest())
            spec = {"cores": {
                "mister.a": dict(system="arcade", files=[{"from": "a.zip", "to": "mame/a.zip"}], mra=mra),
                "mister.b": dict(files=[{"from": "b.zip", "to": "b.md", "unzip": True}], mister={"rom": "boot.rom"})}}
            reply = mock.MagicMock()
            with mock.patch.object(hil_games.urllib.request, "urlopen", return_value=reply) as opened:
                reply.__enter__.return_value.read.return_value = b"<mra/>"
                with self.assertRaisesRegex(hil_games.GameError, "boot.rom"):
                    hil_games.stage(spec, ["mister.b"], root / "none", games, bios)
                (bios / "boot.rom").write_bytes(b"boot")
                config = hil_games.stage(spec, ["mister.a", "mister.other", "mister.b"], root / "out", games, bios)
                self.assertTrue(opened.call_args.args[0].endswith("/R/" + "1" * 40 + "/releases/A%20game.mra"))
                reply.__enter__.return_value.read.return_value = b"changed"
                with self.assertRaisesRegex(hil_games.GameError, "unexpected content"):
                    hil_games.stage(spec, ["mister.a"], root / "changed", games, bios)
            out = root / "out"
            self.assertEqual(config, {"firmware": {}, "mister": {"rom": str(bios / "boot.rom")}, "libraries": [
                {"id": "smoke-a", "system": "arcade", "root": str(out / "mister.a")}]})
            self.assertEqual({str(p.relative_to(out)): p.read_bytes() for p in out.rglob("*") if p.is_file()}, {
                "mister.a/mame/a.zip": b"set", "mister.a/A game.mra": b"<mra/>", "mister.b/b.md": b"rom"})


if __name__ == "__main__":
    unittest.main()
