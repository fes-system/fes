"""Decide when a built core package must be rebuilt (the OS + app model).

An existing .fcore stays in use until one of these holds:

* something the core owns changed since the commit it was built from
  (config/core-ownership.toml plus its producer script, toolchain lock and
  recipe entry), except its review tables, docs and test benches (not_built);
* an interface it declares is no longer offered at the same major version
  (ABI, its interfaces, fabric contracts, and the target programming profile
  in sources/mister-packages/packages, plus config/core-interfaces.toml); a
  minor bump stays compatible;
* someone asked for a rebuild.

Shared RTL, generators and board infrastructure reach a core the next time it
is built, like a statically linked library. Provenance is the repository and
the commit a package was built from; no per-file hashes are needed to decide.
"""
import dataclasses
import hashlib
import json
from pathlib import Path
import subprocess
import tomllib

ROOT = Path(__file__).resolve().parents[1]
OWNERSHIP = ROOT / "config/core-ownership.toml"
CONTRACTS = ROOT / "sources/mister-packages/packages"
INTERFACES = ROOT / "config/core-interfaces.toml"
MISTEROSS = "sources/misteross"
try:
    import cores
except ImportError:  # loaded as scripts.core_ownership
    from scripts import cores

# The generic producer every MiSTer port builds with.
PORT_PRODUCER = cores.PRODUCER_MODULE
# Acceptance requirements and machine-local locations never rebuild a package.
NON_BUILD_RECIPE_FIELDS = frozenset({"hil_check", "hil_kits", "cache_root"})


def _ownership(path=OWNERSHIP):
    data = tomllib.loads(path.read_text())
    if data.get("version") != 1:
        raise ValueError("unsupported core ownership version")
    return data


TEST_SOURCE_SUFFIXES = frozenset({".c", ".cpp", ".h", ".hpp", ".sv", ".svh", ".v"})


def not_built(path):
    """True for an owned file no build reads as design input (Deano, 2026-12-23).

    A core's signoff_bases.py pins shared files' digests, so every shared change
    edits it; its findings are checked when the core is next built. Simulation
    firmware (.S, .asm, .inc), locks and lint settings under sim/ still count,
    because some producers read them.
    """
    path = Path(path)
    return (path.suffix == ".md" or path.name in ("signoff_bases.py", "sim.py")
            or path.name.startswith("test_") and path.suffix == ".py"
            or path.stem.endswith("_tb") and path.suffix in TEST_SOURCE_SUFFIXES
            or "sim" in path.parent.parts and path.suffix in TEST_SOURCE_SUFFIXES)


def owned_paths(recipe, ownership=None):
    """Repository-relative paths whose change rebuilds this board/core cell."""
    data = _ownership() if ownership is None else ownership
    cores = data.get("cores", {})
    board = data.get("boards", {}).get(recipe.board, {})
    if recipe.producer_module == PORT_PRODUCER:
        # A MiSTer port's source is its fork at the pin, which is in the
        # recipe (recipe_digest); here it owns only the board's Quartus lock.
        # The generic producer and the DE25 MiSTer shell are shared like any
        # board infrastructure and reach a port at its next build; the shell's
        # major version, which every port declares, decides rebuilds
        # (incompatibilities).
        if recipe.core_id in cores or recipe.core_id in board:
            raise ValueError("a MiSTer port's ownership comes from its pin, not core-ownership.toml")
        paths = {recipe.lock_path}
    elif recipe.core_id not in cores:
        raise ValueError("no ownership recorded for " + recipe.core_id)
    else:
        paths = {*cores[recipe.core_id], *board.get(recipe.core_id, ()),
                 recipe.producer_script, recipe.lock_path}
    if any(not isinstance(path, str) or not path or path.startswith("/") or ".." in Path(path).parts
           for path in paths):
        raise ValueError("invalid owned path for " + recipe.core_id)
    return sorted(MISTEROSS + "/" + path for path in paths)


def recipe_digest(recipe):
    """Digest of the recipe fields that decide what is built."""
    # Keep the digest of recipes sealed before families could supply a video part.
    # A configured producer and its settings are build inputs.
    fields = {key: value for key, value in dataclasses.asdict(recipe).items()
              if key not in NON_BUILD_RECIPE_FIELDS and not (key == "video_part" and value is None)}
    raw = json.dumps(fields, sort_keys=True, separators=(",", ":"), default=str).encode()
    return hashlib.sha256(raw).hexdigest()


def owned_changes(recipe, built, head, root=ROOT):
    """Owned build inputs changed between the commit a package was built from and head."""
    result = subprocess.run(["git", "-C", str(root), "diff", "--name-only", "--no-renames",
                             built, head, "--", *owned_paths(recipe)],
                            check=True, capture_output=True, text=True)
    return [line for line in result.stdout.splitlines() if line and not not_built(line)]


def _yaml(path):
    import yaml  # PyYAML; the contract files are YAML, read only here.
    return yaml.safe_load(path.read_text())


def _described_interfaces(path=INTERFACES):
    """Majors of the interfaces that have no mister-packages contract."""
    data = tomllib.loads(path.read_text())
    if data.get("version") != 1:
        raise ValueError("unsupported core interfaces version")
    return data["interfaces"]


def contract_registry(root=CONTRACTS):
    """Offered contracts: majors by ABI, interface and fabric id; profiles by platform."""
    abis, interfaces, profiles = {}, {}, {}
    for path in sorted((root / "abi").glob("*.yaml")):
        abi = _yaml(path)
        abis[abi["id"]] = abi["major"]
        for interface in abi.get("interfaces") or ():
            interfaces.setdefault(interface["id"], set()).add(interface["major"])
    for path in sorted((root / "fabric").glob("*.yaml")):
        fabric = _yaml(path)
        interfaces.setdefault(fabric["id"], set()).add(fabric["major"])
    for interface, major in _described_interfaces().items():
        if interface in interfaces:
            raise ValueError(f"{interface} already has a mister-packages contract; drop it from {INTERFACES.name}")
        interfaces[interface] = {major}
    for path in sorted((root / "programming").glob("*.yaml")):
        registry = _yaml(path)
        for profile in registry.get("profiles") or ():
            profiles[(registry["platform"], profile["id"])] = {
                (abi["id"], abi["major"]) for abi in profile.get("abis") or ()}
    return dict(abis=abis, interfaces=interfaces, profiles=profiles)


def incompatibilities(manifest, registry):
    """Why the current platform no longer offers what this package declares."""
    problems = []
    abi = manifest["abi"]
    if registry["abis"].get(abi["id"]) != abi["major"]:
        problems.append(f"ABI {abi['id']} {abi['major']}.x is no longer offered")
    for interface in manifest.get("interfaces") or ():
        if interface["major"] not in registry["interfaces"].get(interface["id"], ()):
            problems.append(f"interface {interface['id']} {interface['major']}.x is no longer offered")
    target = manifest["target"]
    profile = registry["profiles"].get((target["platform"], target.get("programming_profile")))
    if profile is None:
        problems.append(f"programming profile {target.get('programming_profile')} is gone from {target['platform']}")
    elif (abi["id"], abi["major"]) not in profile:
        problems.append(f"programming profile {target['programming_profile']} no longer takes {abi['id']} {abi['major']}.x")
    return problems
