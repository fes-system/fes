"""The core pin registry, config/cores.toml (ADR 0011 D4, ADR 0013).

Each row pins a core at one commit and names its origin. All ports in a
shared fork use the same commit, with one self-contained project per core.

A MiSTer port row (origin mister-port) pins a fork: from it this module derives
the port's DE25 producer recipe (one generic producer for every port), and,
with the fork's fes/port.toml and fes/licenses.json at that commit, the port's
official catalog row. The farm builds, qualifies and publishes ports through
the same cells, channels and keys as native cores.

A native row (origin native) pins a native core family repository (ADR 0013,
docs/native-core-repos.md). The family's cores and recipes come from the
repository's fes/core.toml at the pin, and the farm builds them in the tree
scripts/native_core.py assembles from that commit and the fes_ref it names. A
family is either in-tree (listed in config/core-recipes.toml's families) or
pinned here, never both.

fes does not depend on its pins (ADR 0015): the pin list belongs to the
distribution repository, fes-system/fes-distribution. Its farm runs fes's
scripts in a clean fes checkout with FES_DISTRIBUTION naming its own
checkout, which holds config/cores.toml and the catalog spec. Unset, fes
reads its own tree. Without the file fes has no pinned cores, and
everything here reads as empty. The
Quartus settings every port producer runs with are the shell's toolchain, so
they stay in fes: config/mister-port-producer.toml.
"""
from dataclasses import dataclass
import importlib.util
import json
import os
from pathlib import Path
import re
import sys
import tomllib

ROOT = Path(__file__).resolve().parents[1]
# The distribution checkout (ADR 0015): the pin list and catalog spec.
DISTRIBUTION = Path(os.environ.get("FES_DISTRIBUTION") or ROOT)
REGISTRY_NAME = "config/cores.toml"
REGISTRY = DISTRIBUTION / REGISTRY_NAME
RECIPES = ROOT / "config/core-recipes.toml"
PRODUCER_SETTINGS = ROOT / "config/mister-port-producer.toml"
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


def _slot_checks():
    """core_package, under the name mister_port imports it by to check a port's
    declared slots. It puts sources/misteross on the path for its own import,
    which must not stay ahead of this repository's folders."""
    path = list(sys.path)
    try:
        sys.modules.setdefault("core_package", _misteross_module("core_package"))
    finally:
        sys.path[:] = path


mister_port = _misteross_module("mister_port")
_slot_checks()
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
NATIVE_FIELDS = {"family", "origin", "repo", "commit"}
FAMILY = re.compile(r"[a-z0-9][a-z0-9-]*")
NATIVE_REPOSITORY = "https://github.com/fes-system/fes-{family}"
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


@dataclass(frozen=True)
class Native:
    """A pinned native core family repository (origin native)."""
    family: str
    repo: str
    commit: str


def _native(row, families, repos):
    if not isinstance(row, dict) or set(row) != NATIVE_FIELDS:
        raise ValueError("each native row has exactly " + ", ".join(sorted(NATIVE_FIELDS)))
    family = row["family"]
    if not isinstance(family, str) or not FAMILY.fullmatch(family):
        raise ValueError(f"native family {family!r} must be a lower-case name")
    if row["repo"] != NATIVE_REPOSITORY.format(family=family):
        raise ValueError(f"{family}: repo must be {NATIVE_REPOSITORY.format(family=family)}")
    if not isinstance(row["commit"], str) or not mister_port.COMMIT.match(row["commit"]):
        raise ValueError(f"{family}: commit must be a 40-hex commit id")
    if family in families or row["repo"] in repos:
        raise ValueError(f"{family}: duplicate family or repository")
    families.add(family)
    repos[row["repo"]] = None  # native families own their repository exclusively
    return Native(family, row["repo"], row["commit"])


def port_producer(path=PRODUCER_SETTINGS):
    """The Quartus settings every MiSTer port producer runs with, validated."""
    data = tomllib.loads(Path(path).read_text())
    quartus = data.get("quartus")
    if (set(data) != {"version", "quartus"} or data["version"] != 1 or not isinstance(quartus, dict)
            or set(quartus) != QUARTUS_FIELDS or (quartus["edition"], quartus["device_family"]) != ("pro", "agilex5")):
        raise ValueError("port producer settings need version 1 and quartus settings for Quartus Pro on Agilex 5")
    return dict(quartus)


def _read(path):
    """(ports, natives) from the registry, validated. No registry file: no pins."""
    path = Path(path)
    if not path.exists():
        return [], []
    data = tomllib.loads(path.read_text())
    if set(data) - {"version", "cores"} or data.get("version") != 3:
        raise ValueError("core registry requires version 3 and only cores")
    rows = data.get("cores", [])
    if not isinstance(rows, list):
        raise ValueError("cores must be an array of tables")
    ports, natives, ids, repos, families = [], [], set(), {}, set()
    for row in rows:
        if isinstance(row, dict) and row.get("origin") == NATIVE_ORIGIN:
            natives.append(_native(row, families, repos))
            continue
        if not isinstance(row, dict) or set(row) != ROW_FIELDS:
            raise ValueError("each port row has exactly " + ", ".join(sorted(ROW_FIELDS)))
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
        if row["core_id"] in ids:
            raise ValueError(f"{row['core_id']}: duplicate core id")
        if repos.setdefault(row["repo"], row["commit"]) != row["commit"]:
            raise ValueError(f"{row['repo']}: only ports at the same commit may share a repository")
        ids.add(row["core_id"])
        ports.append(Port(row["core_id"], row["repo"], row["commit"], tuple(row["boards"]), row["release_scope"]))
    return ports, natives


def load(path=REGISTRY):
    """The pinned MiSTer ports, validated."""
    return _read(path)[0]


def natives(path=REGISTRY, recipes_path=RECIPES):
    """The pinned native families. A family still in-tree cannot also be pinned."""
    pinned = _read(path)[1]
    registry = tomllib.loads(Path(recipes_path).read_text())
    in_tree = {item.split("/")[3].removeprefix("fes-") for item in registry.get("families", [])
               if isinstance(item, str) and item.count("/") >= 3}
    for native in pinned:
        if native.family in in_tree:
            raise ValueError(f"{native.family}: still in-tree ({Path(recipes_path).name} families); "
                             "delete the in-tree copy in the PR that pins its repository")
    return pinned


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
    return {port.core_id: port for port in load(path)}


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
    return _catalog_row(port, bare, mister_port.project_tree(bare, port.commit, port.core_id))


def _catalog_row(port, bare, project):
    metadata = mister_port.parse_metadata(mister_port.read_file(bare, project, mister_port.PORT_FILE),
                                          core_id=port.core_id)
    licences = json.loads(mister_port.read_file(bare, project, port_licenses.RECORD))
    upstream = mister_port.upstream_commit(bare, port.commit, metadata.get("mirror_branch", "master"))
    return catalog_row(port, metadata, licences, upstream)


def check_native(native, work):
    """The family repository at the pin passes assembly's checks and names its own family.

    Returns the family contract (scripts/native_core.py read_family). Whether
    fes_ref is on fes main, and the assembly itself, are the farm's to check.
    """
    try:
        import native_core
    except ImportError:  # loaded as scripts.cores
        from scripts import native_core
    try:
        _, family = native_core.read_family(native.repo, native.commit, work)
    except native_core.AssemblyError as error:
        raise ValueError(f"{native.family}: {error}") from error
    if family["family"] != native.family:
        raise ValueError(f"{native.repo} declares family {family['family']!r}, not {native.family!r}")
    return family


def check(path=REGISTRY, cache_root=None, recipes_path=RECIPES):
    """Each pin exists in its repository and its contract passes: port metadata
    and licence record for a fork, fes/core.toml and owned paths for a family."""
    import tempfile
    rows = load(path)
    pinned = natives(path, recipes_path)
    with tempfile.TemporaryDirectory(prefix="fes-port-check-") as scratch:
        for native in pinned:
            work = Path(scratch) / ("family-" + native.family)
            work.mkdir()
            family = check_native(native, work)
            print(f"{native.family}: {native.commit} ok, fes_ref {family['fes_ref']}, "
                  f"{len(family['cores'])} cores")
        cache = Path(cache_root or scratch)
        forks = {}
        for port in rows:
            if port.repo not in forks:
                forks[port.repo] = mister_port.fetch(port.repo, port.commit, cache)
            bare = forks[port.repo]
            project = mister_port.project_tree(bare, port.commit, port.core_id)
            row = _catalog_row(port, bare, project)
            tree = mister_port.export(bare, project, Path(scratch) / ("tree-" + port.name))
            port_licenses.check(tree, mister_port.parse_metadata(
                (tree / mister_port.PORT_FILE).read_bytes(), core_id=port.core_id)["project"])
            print(f"{port.core_id}: {port.commit} ok, {row['license']}")
    return rows, pinned


def move_pin(repo, commit, path=REGISTRY):
    """Move every row for a repository together, keeping comments and layout."""
    if not mister_port.COMMIT.match(commit):
        raise ValueError("commit must be a 40-hex commit id")
    ports, families = _read(path)
    expected = sum(row.repo == repo for row in ports + families)
    text = Path(path).read_text()
    blocks = re.split(r"(?m)^(?=\[\[cores\]\]\s*$)", text)
    matches = [i for i, block in enumerate(blocks)
               if block.startswith("[[cores]]") and re.search(rf'(?m)^repo\s*=\s*"{re.escape(repo)}"\s*$', block)]
    if not expected or len(matches) != expected:
        raise ValueError(f"cannot locate every row for {repo} in the core registry")
    for i in matches:
        blocks[i], count = re.subn(r'(?m)^(commit\s*=\s*")[0-9a-f]{40}(")', rf"\g<1>{commit}\g<2>", blocks[i])
        if count != 1:
            raise ValueError(f"{repo}'s row has no single commit line")
    updated = "".join(blocks)
    if updated != text:
        Path(path).write_text(updated)
    return updated != text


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
        if REGISTRY_NAME not in changed:
            load()
            natives()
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
