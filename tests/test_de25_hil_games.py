"""The games the DE25 kit tests play are staged whole or not at all."""
import ast
import hashlib
import os
import json
from pathlib import Path
import sys
import textwrap
import tempfile
import unittest
from unittest import mock
import zipfile
import xml.etree.ElementTree as ET

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/powerboat"))
import de25_hil_games as hil_games  # noqa: E402


class GamesTest(unittest.TestCase):
    def test_every_arcade_core_lists_a_zip_without_an_mra(self):
        """The kit test brings its own MRA; a player has only the MAME zip."""
        builtin = {hashlib.sha256(path.read_bytes()).hexdigest()
                   for path in (ROOT / "sources/FogCast/catalog/arcademra").glob("*.mra")}
        for core, entry in hil_games.load()["cores"].items():
            if entry.get("system") == "arcade":
                with self.subTest(core=core):
                    if entry["files"]:
                        self.assertIn(entry["mra"]["sha256"], builtin)
                    else:
                        self.assertEqual(core, "mister.pong")

    def test_pong_stages_the_pinned_mra_without_a_rom_set(self):
        spec = hil_games.load()
        entry = spec["cores"]["mister.pong"]
        self.assertEqual(entry["files"], [])
        data = b"<misterromdescription/>"
        entry["mra"]["sha256"] = hashlib.sha256(data).hexdigest()
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(hil_games.urllib.request, "urlopen") as opened:
            root = Path(tmp)
            opened.return_value.__enter__.return_value.read.return_value = data
            config = hil_games.stage(spec, ["mister.pong"], root / "out",
                                     root / "missing-games", root / "missing-bios")
            library = root / "out" / "mister.pong"
            self.assertEqual(config["libraries"], [
                {"id": "smoke-pong", "system": "arcade", "root": str(library)}])
            self.assertEqual((library / "Pong (Rev E).mra").read_bytes(), data)
            self.assertIn("/Arcade-Pong_MiSTer/9414834ac955f03d59eb35d71857d723b9b7ee66/",
                          opened.call_args.args[0])

    def test_pong_selection_fails_closed(self):
        selected = {"id": "pong", "title": "Pong (Rev E)", "system": "arcade"}
        wrong = {"id": "other", "title": selected["title"], "system": "spectrum"}
        self.assertEqual(hil_games.select_pong([wrong, selected]), "pong")
        for games in ([], [wrong], [selected, selected]):
            with self.subTest(games=games), self.assertRaises(hil_games.GameError):
                hil_games.select_pong(games)

    def test_empty_files_require_an_arcade_mra(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "games.toml"
            for entry in ('files = []', 'system = "arcade"\nfiles = []',
                          'system = "spectrum"\nfiles = []\nmra = {commit="' + '1' * 40
                          + '", sha256="' + '2' * 64 + '"}'):
                path.write_text('[cores."mister.test"]\n' + entry + '\n')
                with self.subTest(entry=entry), self.assertRaises(ValueError):
                    hil_games.load(path)

    def test_pong_smoke_driver_selects_the_staged_game(self):
        shell = (ROOT / "scripts/powerboat/hil-de25-core.sh").read_text()
        marker = '  python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = shell.index("\n", shell.index(marker)) + 1
        patch = ast.parse(shell[start:shell.index("\nPY\n", start)])
        assignment = next(node for node in patch.body if isinstance(node, ast.Assign)
                          and any(isinstance(target, ast.Name) and target.id == "new_entry"
                                  for target in node.targets))
        entry = ast.literal_eval(assignment.value)
        code = "def choose():\n" + textwrap.indent(textwrap.dedent(entry), "    ") + "\n    return game, entry\n"
        scan, req, check = mock.Mock(), mock.Mock(), mock.Mock()
        req.return_value = {"games": [{"id": "pong", "title": "Pong (Rev E)", "system": "arcade"}]}
        namespace = {"os": os, "cli": scan, "req": req, "check": check}
        exec(compile(code, "<nightly smoke entry>", "exec"), namespace)
        with mock.patch.dict(os.environ, {"C_CORE_ID": "mister.pong",
                                         "C_GAME_TOOL": str(ROOT / "scripts/powerboat/de25_hil_games.py")}):
            game, selected = namespace["choose"]()
            self.assertEqual((game, selected["core_id"]), ("pong", "mister.pong"))
            scan.assert_called_once_with("scan-pong", "scan", timeout=300)
            req.return_value = {"games": []}
            with self.assertRaises(ValueError):
                namespace["choose"]()

    def test_rushnattack_stages_original_synthetic_diagnostic(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            out = root / "out"
            config = hil_games.stage({"cores": {}}, ["mister.rshnatk"], out,
                                     root / "missing-games", root / "missing-bios")
            library = out / "mister.rshnatk"
            self.assertEqual(config["libraries"], [
                {"id": "smoke-rshnatk", "system": "arcade", "root": str(library)}])
            xml = ET.fromstring((library / "FES Rushn Attack synthetic diagnostic.mra").read_text())
            self.assertEqual(xml.findtext("name"), "FES Rushn Attack synthetic diagnostic")
            self.assertEqual(xml.findtext("rbf"), "rshnatk")
            roms = {rom.attrib["index"]: rom for rom in xml.findall("rom")}
            self.assertEqual(bytes.fromhex(roms["1"].findtext("part")), b"\x01")
            payload = bytes.fromhex(roms["0"].findtext("part"))
            self.assertEqual(len(payload), 148000)
            self.assertEqual(hashlib.sha256(payload).hexdigest(),
                             "e72b491f49f2a3a144e8d5c2675ec5ecaa5df54283b4080cfb7d3c05e66fb7ce")
            self.assertEqual(roms["0"].attrib["md5"], hashlib.md5(payload, usedforsecurity=False).hexdigest())

    def test_rushnattack_frame_requires_the_raw_diagnostic_image(self):
        frame = {"w": 240, "h": 224, "center_sha": "0be79613cc1cc2e1",
                 "bright_frac": 0.9369, "settled": True}
        self.assertTrue(hil_games.rushnattack_diagnostic_frame(frame))
        for change in ({"center_sha": "1c71ec6b184ef378", "bright_frac": 0.0},
                       {"w": 1920, "h": 1080}, {"settled": False}, {"bright_frac": 0.0}):
            with self.subTest(change=change):
                self.assertFalse(hil_games.rushnattack_diagnostic_frame({**frame, **change}))
        self.assertFalse(hil_games.rushnattack_diagnostic_frame(None))

    def test_rushnattack_selection_fails_closed(self):
        selected = {"id": "diagnostic", "title": "FES Rushn Attack synthetic diagnostic", "system": "arcade"}
        unrelated = {"id": "other", "title": selected["title"], "system": "spectrum"}
        self.assertEqual(hil_games.select_rushnattack_diagnostic([unrelated, selected]), "diagnostic")
        for games in ([], [unrelated], [selected, selected]):
            with self.subTest(games=games), self.assertRaises(hil_games.GameError):
                hil_games.select_rushnattack_diagnostic(games)

    def test_rushnattack_smoke_driver_selects_staged_media(self):
        shell = (ROOT / "scripts/powerboat/hil-de25-core.sh").read_text()
        marker = '  python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = shell.index("\n", shell.index(marker)) + 1
        patch = ast.parse(shell[start:shell.index("\nPY\n", start)])
        assignment = next(node for node in patch.body if isinstance(node, ast.Assign)
                          and any(isinstance(target, ast.Name) and target.id == "new_entry"
                                  for target in node.targets))
        entry = ast.literal_eval(assignment.value)
        code = "def choose():\n" + textwrap.indent(textwrap.dedent(entry), "    ") + "\n    return game, entry\n"
        scan, req, check = mock.Mock(), mock.Mock(), mock.Mock()
        game = {"id": "staged-diagnostic", "title": "FES Rushn Attack synthetic diagnostic", "system": "arcade"}
        req.return_value = {"games": [game]}
        namespace = {"os": os, "cli": scan, "req": req, "check": check}
        exec(compile(code, "<nightly smoke entry>", "exec"), namespace)
        with mock.patch.dict(os.environ, {"C_CORE_ID": "mister.rshnatk",
                                         "C_GAME_TOOL": str(ROOT / "scripts/powerboat/de25_hil_games.py")}):
            selected, entry = namespace["choose"]()
            self.assertEqual(selected, "staged-diagnostic")
            self.assertEqual(entry["core_id"], "mister.rshnatk")
            scan.assert_called_once_with("scan-rshnatk", "scan", timeout=300)
            req.assert_called_once_with("/api/v1/games?q=synthetic", "games-rshnatk")
            req.return_value = {"games": []}
            with self.assertRaisesRegex(ValueError, "expected exactly one"):
                namespace["choose"]()

    def test_jtframe_stages_pinned_jtbin_descriptions_with_local_sets(self):
        spec = hil_games.load()
        cores = {
            "mister.jts16": ("fantzone",),
            "mister.jts18": ("shdancer",),
            "mister.jtoutrun": ("outrun",),
            "mister.jtharier": ("hangon",),
            "mister.jtshanon": ("shangon",),
            "mister.jts16b": ("goldnaxe",),
            "mister.jtcps1": ("ffight",),
            "mister.jtcps15": ("dino", "qsound"),
            "mister.jtcps2": ("progear", "qsound"),
        }
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(hil_games.urllib.request, "urlopen") as opened:
            root = Path(tmp)
            for core, sets in cores.items():
                entry = spec["cores"][core]
                for item in entry["files"]:
                    path = root / "games" / item["from"]
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_bytes(path.stem.encode())
                mra = entry["mra"]
                data = b"<mra/>"
                mra["sha256"] = hashlib.sha256(data).hexdigest()
                opened.return_value.__enter__.return_value.read.return_value = data
                cfg = hil_games.stage(spec, [core], root / "out", root / "games", root / "bios")
                library = root / "out" / core
                self.assertEqual(cfg["libraries"][0]["system"], "arcade")
                self.assertEqual(cfg["libraries"][0]["root"], str(library))
                self.assertEqual((library / Path(mra["path"]).name).read_bytes(), data)
                self.assertEqual({p.name: p.read_bytes() for p in (library / "mame").iterdir()},
                                 {name + ".zip": name.encode() for name in sets})
                url = opened.call_args.args[0]
                self.assertTrue(url.startswith("https://raw.githubusercontent.com/jotego/jtbin/"
                                               + mra["commit"] + "/mra/"), url)

    def test_model3_stages_vf3_zip_for_model3_system(self):
        spec = hil_games.load()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "games" / spec["cores"]["fes.model3"]["files"][0]["from"]
            source.parent.mkdir(parents=True, exist_ok=True)
            source.write_bytes(b"vf3")
            cfg = hil_games.stage(spec, ["fes.model3"], root / "out", root / "games", root / "bios")
            library = root / "out" / "fes.model3"
            self.assertEqual(cfg["libraries"], [{"id": "smoke-model3", "system": "model3", "root": str(library)}])
            self.assertEqual((library / "vf3.zip").read_bytes(), b"vf3")

    def test_every_game_has_steps_and_a_step_finds_each_file(self):
        steps = json.loads((ROOT / "config/de25-conformance.json").read_text())["cores"]
        for core, entry in hil_games.load()["cores"].items():
            args = [a for s in steps[core]["steps"] for a in s.get("cli", [])]
            imported = [a[5:] for a in args if a.startswith("game:")]
            # A disc's step names its CUE, which names its BIN.
            named = [f["to"] for f in entry["files"]
                     if not any(o["to"] == f["to"][:-4] + ".cue" and f["to"].endswith(".bin") for o in entry["files"])]
            self.assertEqual(imported, [] if "system" in entry else named, core)
            self.assertEqual("scan" in args, "system" in entry, core)

    def test_megacd_stage_keeps_firmware_and_existing_saves_out_of_library(self):
        spec = hil_games.load()
        core = "mister.megacd"
        entry = spec["cores"][core]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            games, bios, out = root / "games", root / "bios", root / "out"
            for item in entry["files"]:
                path = games / item["from"]
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b"disc")
            path.with_suffix(".srm").write_bytes(b"private")
            pack = bios / entry["firmware"]["mega_cd_bios"]["zip"]
            pack.parent.mkdir(parents=True)
            data = bytes(128 << 10)
            with zipfile.ZipFile(pack, "w") as archive:
                archive.writestr("../outside", data)
            cfg = hil_games.stage(spec, [core], out, games, bios)
            library = out / core
            self.assertEqual(cfg["libraries"], [{"id": "smoke-megacd", "root": str(library), "system": "segacd"}])
            self.assertEqual(sorted(p.suffix for p in library.iterdir()), [".bin", ".cue"])
            image = Path(cfg["firmware"]["mega_cd_bios"])
            self.assertEqual(image.read_bytes(), data)
            self.assertTrue(image.is_relative_to(out / "firmware"))
            self.assertEqual(image.name, "mega_cd_bios")
            self.assertEqual(path.with_suffix(".srm").read_bytes(), b"private")
            for n, size in [(1, 123), (2, len(data))]:
                with zipfile.ZipFile(pack, "w") as archive:
                    for i in range(n):
                        archive.writestr(str(i), data[:size])
                with self.assertRaises(hil_games.GameError):
                    hil_games.stage(spec, [core], root / str(n), games, bios)

    def test_cdi_stages_the_disc_from_its_archive(self):
        spec = hil_games.load()
        files = spec["cores"]["fes.cdi"]["files"]
        cue, disc = (f["to"] for f in files)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            pack = root / "games" / files[0]["from"]
            pack.parent.mkdir(parents=True)
            sheet = f'FILE "{disc}" BINARY\n  TRACK 01 CDI/2352\n    INDEX 01 00:00:00\n'
            with zipfile.ZipFile(pack, "w") as archive:
                archive.writestr(disc, b"sectors")
                archive.writestr(cue, sheet)
            cfg = hil_games.stage(spec, ["fes.cdi"], root / "out", root / "games", root / "bios")
            self.assertEqual(cfg, {"firmware": {}, "mister": {}, "libraries": []})
            self.assertEqual({p.name: p.read_bytes() for p in (root / "out/fes.cdi").iterdir()},
                             {cue: sheet.encode(), disc: b"sectors"})
            with zipfile.ZipFile(pack, "w") as archive:
                archive.writestr(cue, sheet)
            with self.assertRaisesRegex(hil_games.GameError, "0 files named .*bin"):
                hil_games.stage(spec, ["fes.cdi"], root / "none", root / "games", root / "bios")

    def test_unzip_is_true_or_a_name(self):
        with tempfile.TemporaryDirectory() as tmp:
            spec = Path(tmp) / "games.toml"
            for value, good in (("true", True), ('"a.cue"', True), ("false", False), ('""', False), ("1", False)):
                spec.write_text(f'[cores."fes.x"]\nfiles = [{{from="x.zip",to="x",unzip={value}}}]\n')
                with self.subTest(value=value):
                    if good:
                        hil_games.load(spec)
                    else:
                        with self.assertRaises(ValueError):
                            hil_games.load(spec)

    def test_firmware_archive_settings(self):
        with tempfile.TemporaryDirectory() as tmp:
            spec = Path(tmp) / "games.toml"
            for key, path, size in [("rom", "../other.zip", 10), ("../rom", "a.zip", 10),
                                    ("rom", "a.zip", 0), ("rom", "a.zip", "true")]:
                spec.write_text('[cores."mister.test"]\nfiles = [{from="x",to="x"}]\n'
                                f'[cores."mister.test".firmware."{key}"]\nzip="{path}"\nbytes={size}\n')
                with self.assertRaises(ValueError):
                    hil_games.load(spec)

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
