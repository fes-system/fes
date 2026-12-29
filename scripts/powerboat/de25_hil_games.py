#!/usr/bin/env python3
"""Stage the games the DE25 kit tests play (config/de25-hil-games.toml).

    de25_hil_games.py --out DIR CORE_ID...

hil-de25-core.sh runs this before it claims a kit. DIR/<core id>/ becomes the
library of each listed core that has a game, and DIR/config.json the FogCast
settings that go with them. A core without an entry is skipped. A file that is
missing or not the expected one is named on stdout, with exit status 1.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import sys
import tomllib
import urllib.parse
import urllib.request
import zipfile

SPEC = Path(__file__).resolve().parents[2] / "config" / "de25-hil-games.toml"
KEYS = {"system", "files", "mra", "firmware", "mister", "needs"}
ARCADE_FIXTURES = runpy.run_path(str(Path(__file__).with_name("de25_arcade_fixtures.py")))


class GameError(ValueError):
    pass


def load(path: Path = SPEC) -> dict:
    spec = tomllib.loads(path.read_text())
    for core, entry in spec["cores"].items():
        if not re.fullmatch(r"(?:fes|mister)\.[a-z0-9-]+", core) or set(entry) - KEYS or not entry.get("files"):
            raise ValueError(f"{core}: unknown setting or no files")
        if any(f.get("unzip", True) is not True and not (isinstance(f["unzip"], str) and f["unzip"])
               for f in entry["files"]):
            raise ValueError(f"{core}: unzip is true or the name of one file in the archive")
        names = [Path(f["to"]) for f in entry["files"]] + [Path(f["from"]) for f in entry["files"]]
        for key in ("firmware", "mister"):
            for name, value in entry.get(key, {}).items():
                if isinstance(value, str):
                    names.append(Path(value))
                elif (isinstance(value, dict) and set(value) == {"zip", "bytes"}
                      and isinstance(value["zip"], str) and value["zip"]
                      and type(value["bytes"]) is int and value["bytes"] > 0
                      and re.fullmatch(r"[a-z0-9_]+", name)):
                    names.append(Path(value["zip"]))
                else:
                    raise ValueError(f"{core}: invalid firmware file for {name}")
        names += map(Path, entry.get("needs", []))
        if any(p.is_absolute() or ".." in p.parts for p in names):
            raise ValueError(f"{core}: a path leaves its folder")
        mra = entry.get("mra")
        if mra and (not re.fullmatch("[0-9a-f]{40}", mra["commit"]) or not re.fullmatch("[0-9a-f]{64}", mra["sha256"])):
            raise ValueError(f"{core}: the mra needs a commit and its sha256")
    return spec


def present(path: Path) -> Path:
    if not (path.is_dir() or path.is_file() and path.stat().st_size):
        raise GameError(f"test file missing: {path}")
    return path


def fetch_mra(mra: dict) -> bytes:
    repo = mra["repo"]
    if repo != "jotego/jtbin":
        repo = "fes-system/" + repo
    url = (f"https://raw.githubusercontent.com/{repo}/{mra['commit']}/"
           + urllib.parse.quote(mra["path"]))
    try:
        with urllib.request.urlopen(url, timeout=60) as reply:
            data = reply.read(1 << 20)
    except OSError as exc:
        raise GameError(f"could not fetch {url}: {exc}") from exc
    if hashlib.sha256(data).hexdigest() != mra["sha256"]:
        raise GameError(f"unexpected content: {url}")
    return data


def unpack_one(source: Path, dest: Path, size: int | None = None, name: str | None = None) -> None:
    """Copy the archive's only file, or the only one called name, to dest."""
    with zipfile.ZipFile(source) as archive:
        members = [m for m in archive.infolist() if not m.is_dir() and name in (None, m.filename)]
        if len(members) != 1:
            raise GameError(f"{source} holds {len(members)} files{f' named {name}' if name else ''}, not one")
        if size is not None and members[0].file_size != size:
            raise GameError(f"{source} must contain a {size}-byte image")
        # Never use the archive member's name as a path.
        dest.write_bytes(archive.read(members[0]))


def stage(spec: dict, cores: list[str], out: Path, games: Path, bios: Path) -> dict:
    config = {"firmware": {}, "mister": {}, "libraries": []}
    for core in cores:
        if core in ARCADE_FIXTURES["TITLES"]:
            library = out / core
            library.mkdir(parents=True)
            title = ARCADE_FIXTURES["TITLES"][core]
            (library / (title + ".mra")).write_text(ARCADE_FIXTURES["diagnostic"](core), encoding="utf-8")
            config["libraries"].append({"id": "smoke-" + core.split(".")[1],
                                        "system": "arcade", "root": str(library)})
            continue
        entry = spec["cores"].get(core)
        if entry is None:
            continue
        for name in entry.get("needs", []):
            present(bios / name)
        for key in ("firmware", "mister"):
            for name, value in entry.get(key, {}).items():
                if isinstance(value, str):
                    path = present(bios / value)
                else:
                    path = out / "firmware" / core / key / name
                    path.parent.mkdir(parents=True, exist_ok=True)
                    unpack_one(present(bios / value["zip"]), path, value["bytes"])
                config[key][name] = str(path)
        library = out / core
        library.mkdir(parents=True)
        for item in entry["files"]:
            source, dest = present(games / item["from"]), library / item["to"]
            dest.parent.mkdir(parents=True, exist_ok=True)
            if item.get("unzip"):
                unpack_one(source, dest, name=None if item["unzip"] is True else item["unzip"])
            else:
                shutil.copyfile(source, dest)
        if "mra" in entry:
            (library / Path(entry["mra"]["path"]).name).write_bytes(fetch_mra(entry["mra"]))
        if "system" in entry:
            config["libraries"].append(
                {"id": "smoke-" + core.split(".")[1], "system": entry["system"], "root": str(library)})
    return config


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("cores", nargs="+")
    args = parser.parse_args(argv)
    spec = load()
    args.out.mkdir(parents=True, exist_ok=True)
    try:
        config = stage(spec, args.cores, args.out, Path(os.environ.get("FES_DE25_GAMES") or spec["games"]),
                       Path(os.environ.get("FES_DE25_BIOS") or spec["bios"]))
    except (GameError, OSError, zipfile.BadZipFile) as exc:
        print(exc)
        return 1
    (args.out / "config.json").write_text(json.dumps(config))
    return 0


if __name__ == "__main__":
    sys.exit(main())
