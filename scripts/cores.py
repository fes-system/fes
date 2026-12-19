"""The core pin registry, config/cores.toml (ADR 0011 D4, ADR 0013).

Each row pins one core repository at one commit and names its origin. Today
every row is a MiSTer port fork: from a row this module derives the port's
DE25 producer recipe (one generic producer for every port), and, with the
fork's fes/port.toml and fes/licenses.json at that commit, the port's official
catalog row. The farm builds, qualifies and publishes ports through the same
cells, channels and keys as native cores. Native family repositories (ADR
0013) get rows once the first one exists; until then a native row is refused.
"""
from dataclasses import dataclass
import importlib.util
import json
from pathlib import Path
import re
import sys
import tomllib

ROOT = Path(__file__).resolve().parents[1]
REGISTRY = ROOT / "config/cores.toml"
MISTEROSS = ROOT / "sources/misteross"


def _misteross_module(name):
    """A module from sources/misteross/scripts, which the port producer also uses."""
    qualified = "misteross_" + name
    if qualified not in sys.modules:
        spec = importlib.util.spec_from_file_location(qualified, MISTEROSS / "scripts" / (name + ".py"))
        module = importlib.util.module_from_spec(spec)
        sys.modules[qualified] = module
        spec.loader.exec_module(module)
    return sys.modules[qualified]


mister_port = _misteross_module("mister_port")
port_licenses = _misteross_module("port_licenses")
core_family = _misteross_module("core_family")

BOARD = "de25-nano"
PLATFORM = "de25_nano"
PRODUCER_SCRIPT = "boards/de25nano/producers/build_mister_port_package.py"
PRODUCER_MODULE = "boards.de25nano.producers.build_mister_port_package"
LOCK_PATH = "boards/de25nano/quartus.lock"
PROGRAMMING_PROFILE = "de25-mister-shell-v1"
RELEASE_SCOPES = ("v1", "v2", "held-back")
ROW_FIELDS = {"core_id", "origin", "repo", "commit", "boards", "release_scope"}
PORT_ORIGIN = "mister-port"
NATIVE_ORIGIN = "native"
QUARTUS_FIELDS = {"version", "edition", "device_family", "seeds", "threads"}


@dataclass(frozen=True)
class Port:
    """A pinned MiSTer port fork (origin mister-port)."""
    core_id: str
    repo: str
    commit: str
    boards: tuple
    release_scope: str

    @property
    def name(self):
        return self.core_id.split(".", 1)[1]


def load(path=REGISTRY):
    """(ports, port producer settings) from the registry, validated."""
    data = tomllib.loads(Path(path).read_text())
    if set(data) - {"version", "cores", "producer"} or data.get("version") != 2:
        raise ValueError("core registry requires version 2 and only cores and producer")
    producer = data.get("producer")
    if not isinstance(producer, dict) or set(producer) != {PORT_ORIGIN}:
        raise ValueError("core registry needs exactly [producer.mister-port]")
    settings = producer[PORT_ORIGIN]
    quartus = settings.get("quartus") if isinstance(settings, dict) else None
    if (not isinstance(settings, dict) or set(settings) != {"quartus"} or not isinstance(quartus, dict)
            or set(quartus) != QUARTUS_FIELDS or (quartus["edition"], quartus["device_family"]) != ("pro", "agilex5")):
        raise ValueError("[producer.mister-port] needs quartus settings for Quartus Pro on Agilex 5")
    rows = data.get("cores", [])
    if not isinstance(rows, list):
        raise ValueError("cores must be an array of tables")
    ports, ids, repos = [], set(), set()
    for row in rows:
        if not isinstance(row, dict) or set(row) != ROW_FIELDS:
            raise ValueError("each core row has exactly " + ", ".join(sorted(ROW_FIELDS)))
        if row["origin"] == NATIVE_ORIGIN:
            raise ValueError(f"{row['core_id']}: native core rows arrive with the first family repository (ADR 0013)")
        if row["origin"] != PORT_ORIGIN:
            raise ValueError(f"{row['core_id']}: origin must be {PORT_ORIGIN} or {NATIVE_ORIGIN}")
        if not mister_port.CORE_ID.match(str(row["core_id"])):
            raise ValueError(f"port core_id {row['core_id']!r} must be mister.<name>")
        mister_port.fork_name(row["repo"])
        if not mister_port.COMMIT.match(str(row["commit"])):
            raise ValueError(f"{row['core_id']}: commit must be a 40-hex commit id")
        if row["boards"] != [BOARD]:
            raise ValueError(f"{row['core_id']}: ports build for {BOARD} only")
        if row["release_scope"] not in RELEASE_SCOPES:
            raise ValueError(f"{row['core_id']}: invalid release_scope")
        if row["core_id"] in ids or row["repo"] in repos:
            raise ValueError(f"{row['core_id']}: duplicate core id or repository")
        ids.add(row["core_id"])
        repos.add(row["repo"])
        ports.append(Port(row["core_id"], row["repo"], row["commit"], tuple(row["boards"]), row["release_scope"]))
    return ports, dict(quartus)


def environment_stem(port):
    return "FES_MISTER_" + re.sub(r"[^A-Z0-9]", "_", port.name.upper())


def recipe_entry(port, quartus):
    """The generic port producer's recipe for this port, in core-recipes.toml form."""
    stem = environment_stem(port)
    return {
        "core_id": port.core_id,
        "board": BOARD,
        "toolchain": "quartus",
        "front_end": "quartus-pro",
        "identity_version": 2,
        "producer_script": PRODUCER_SCRIPT,
        "producer_module": PRODUCER_MODULE,
        "authenticate": "_authenticate_tools",
        "lock_path": LOCK_PATH,
        # The pin is a build input: a moved pin changes the recipe digest and
        # makes the cell stale (scripts/core_ownership.py).
        "producer_arguments": ["--port-core-id", port.core_id, "--port-repo", port.repo, "--port-commit", port.commit],
        "producer_options": {"port_core_id": port.core_id, "port_repo": port.repo, "port_commit": port.commit},
        "selection_filename": f"mister-{port.name}.package-selection.toml",
        "package_dir_env": stem + "_PACKAGE_DIR",
        "package_selection_env": stem + "_PACKAGE_SELECTION",
        "quartus_role": "generic DE25 MiSTer port producer",
        "quartus": dict(quartus),
    }


def by_core(path=REGISTRY):
    return {port.core_id: port for port in load(path)[0]}


def catalog_row(port, metadata, licences, upstream):
    """The official catalog spec row for a qualified port.

    metadata is the fork's parsed fes/port.toml, licences its fes/licenses.json
    record and upstream the upstream commit last merged, all at the pin.
    """
    if licences.get("problems") or not licences.get("expression"):
        raise ValueError(f"{port.core_id}: licence gate refused; the port cannot be published")
    row = {
        "core_id": port.core_id,
        "system": metadata["system"],
        "family_id": metadata.get("family_id", metadata["system"]),
        "label": metadata["label"],
        "core_class": metadata["core_class"],
        "origin": "mister-port",
        "standing": metadata["standing"],
        "release_scope": port.release_scope,
        "license": port_licenses.catalog_license(licences["expression"]),
        "homepage": port.repo,
        "source": {"repo": port.repo, "commit": port.commit,
                   "upstream_repo": metadata["upstream_repo"], "upstream_commit": upstream},
        "compatibility": {"platform": PLATFORM, "programming_profile": PROGRAMMING_PROFILE},
        "media_profile": dict(metadata["media_profile"]),
    }
    for field in ("description",):
        if metadata.get(field):
            row[field] = metadata[field]
    if metadata.get("credits"):
        row["credits"] = list(metadata["credits"])
    if metadata.get("presentation"):
        row["presentation"] = dict(metadata["presentation"])
    return row


def fetch_catalog_row(port, cache_root):
    """catalog_row for a port, read from its fork at the pinned commit."""
    bare = mister_port.fetch(port.repo, port.commit, cache_root)
    metadata = mister_port.parse_metadata(mister_port.read_file(bare, port.commit, mister_port.PORT_FILE),
                                          core_id=port.core_id)
    licences = json.loads(mister_port.read_file(bare, port.commit, port_licenses.RECORD))
    upstream = mister_port.upstream_commit(bare, port.commit, metadata.get("mirror_branch", "master"))
    return catalog_row(port, metadata, licences, upstream)


def check(path=REGISTRY, cache_root=None):
    """Each pin exists on its fork's fes branch, and its port metadata and licence record pass."""
    import tempfile
    rows, _ = load(path)
    with tempfile.TemporaryDirectory(prefix="fes-port-check-") as scratch:
        cache = Path(cache_root or scratch)
        for port in rows:
            row = fetch_catalog_row(port, cache)
            tree = mister_port.export(mister_port.fetch(port.repo, port.commit, cache), port.commit,
                                      Path(scratch) / ("tree-" + port.name))
            port_licenses.check(tree, mister_port.parse_metadata(
                (tree / mister_port.PORT_FILE).read_bytes(), core_id=port.core_id)["project"])
            print(f"{port.core_id}: {port.commit} ok, {row['license']}")
    return rows


def move_pin(repo, commit, path=REGISTRY):
    """Rewrite one row's pinned commit in place, keeping the file's comments and layout."""
    if not mister_port.COMMIT.match(commit):
        raise ValueError("commit must be a 40-hex commit id")
    text = Path(path).read_text()
    blocks = re.split(r"(?m)^(?=\[\[cores\]\]\s*$)", text)
    matches = [i for i, block in enumerate(blocks)
               if block.startswith("[[cores]]") and re.search(rf'(?m)^repo\s*=\s*"{re.escape(repo)}"\s*$', block)]
    if len(matches) != 1:
        raise ValueError(f"{repo} has no single row in the core registry")
    block = blocks[matches[0]]
    updated, count = re.subn(r'(?m)^(commit\s*=\s*")[0-9a-f]{40}(")', rf"\g<1>{commit}\g<2>", block)
    if count != 1:
        raise ValueError(f"{repo}'s row has no single commit line")
    blocks[matches[0]] = updated
    Path(path).write_text("".join(blocks))
    load(path)
    return updated != block


def main(argv=None):
    import argparse
    parser = argparse.ArgumentParser(description="Check the core pin registry, or move one pin.")
    parser.add_argument("command", choices=("check", "pin"))
    parser.add_argument("--paths-json-file", type=Path,
                        help="changed paths; the pins are fetched only when the registry changed")
    parser.add_argument("--repo", help="pin: the repository whose row moves")
    parser.add_argument("--commit", help="pin: the new commit on the repository's fes branch")
    args = parser.parse_args(argv)
    if args.command == "pin":
        try:
            moved = move_pin(args.repo, args.commit)
        except ValueError as error:
            print("cores:", error, file=sys.stderr)
            return 1
        print("moved" if moved else "unchanged")
        return 0
    if args.paths_json_file is not None:
        changed = json.loads(args.paths_json_file.read_text())
        if str(REGISTRY.relative_to(ROOT)) not in changed:
            load()
            print("cores: registry unchanged; pins not fetched")
            return 0
    try:
        check()
    except (ValueError, mister_port.PortError, port_licenses.LicenceError) as error:
        print("cores:", error, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
