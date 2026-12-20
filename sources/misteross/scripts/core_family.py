"""A native core family's in-tree contract file (ADR 0013).

Each family that is being made ready for its own repository keeps its rows in
``cores/fes-<family>/fes/core.toml`` (relative to sources/misteross), not in
the parent's ``config/core-recipes.toml`` and ``scripts/ci_simulations.py``.
The file has the schema of a family repository's ``fes/core.toml``
(docs/native-core-repos.md). ``fes_ref`` is optional: a family repository
pins it, and scripts/native_core.py keeps it when it assembles the family into
a fes tree; an in-tree family file has none. The registry names each family file in its ``families`` list (paths from
the FES root), so a producer reads named files and never lists directories.
Readers merge the family recipes with the registry's and refuse duplicates.

``hdmi_pr_personas`` (optional) names the family's DE25 HDMI+PR shell persona
modules, as paths from sources/misteross under the family's own
``boards/de25nano/<family>/hdmi_pr_persona/`` directory. The shell build
reads them from here and still builds every persona in one sealed project.
"""
from pathlib import Path
import re
import tomllib

_LISTED = re.compile(r"sources/misteross/cores/fes-([a-z0-9][a-z0-9-]*)/fes/core\.toml")
FIELDS = {"version", "family", "cores", "recipes", "simulations"}
OPTIONAL = {"hdmi_pr_personas", "fes_ref"}
_COMMIT = re.compile(r"[0-9a-f]{40}")
_PERSONA = re.compile(r"boards/de25nano/([a-z0-9][a-z0-9-]*)/hdmi_pr_persona/persona_[a-z0-9][a-z0-9_]*\.py")
TIERS = ("full", "smoke")
_NAME = re.compile(r"[a-z0-9][a-z0-9-]*")
_CORE_ID = re.compile(r"fes\.[a-z0-9][a-z0-9-]*")
_TARGET = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]*( [A-Za-z0-9][A-Za-z0-9_.-]*)*")


class FamilyError(ValueError):
    """A family contract file is malformed."""


def paths(registry, fes_root):
    """The family files a parsed registry lists, as paths under ``fes_root``."""
    listed = registry.get("families", [])
    if (not isinstance(listed, list) or len(set(map(str, listed))) != len(listed)
            or any(not isinstance(item, str) or not _LISTED.fullmatch(item) for item in listed)):
        raise FamilyError("families must list distinct sources/misteross/cores/fes-<family>/fes/core.toml paths")
    return [Path(fes_root) / item for item in listed]


def _targets(value, where):
    if (not isinstance(value, list) or not value
            or any(not isinstance(item, str) or not _TARGET.fullmatch(item) for item in value)
            or len(set(value)) != len(value)):
        raise FamilyError(where + ": make targets must be a nonempty list of distinct target strings")
    return tuple(value)


def load(path, data=None):
    """Validate one family file. ``data`` is its bytes when the caller captured them."""
    path = Path(path)
    try:
        document = tomllib.loads((path.read_bytes() if data is None else data).decode("utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise FamilyError(f"{path}: {error}") from error
    if not FIELDS <= set(document) <= FIELDS | OPTIONAL:
        raise FamilyError(f"{path}: fields must be {sorted(FIELDS)}, optionally {sorted(OPTIONAL)}")
    if type(document["version"]) is not int or document["version"] != 1:
        raise FamilyError(f"{path}: unsupported version")
    if "fes_ref" in document and not (isinstance(document["fes_ref"], str) and _COMMIT.fullmatch(document["fes_ref"])):
        raise FamilyError(f"{path}: fes_ref must be a 40-hex fes-system/fes commit")
    family = document["family"]
    if not isinstance(family, str) or not _NAME.fullmatch(family):
        raise FamilyError(f"{path}: family must be a lower-case name")
    if path.parent.name != "fes" or path.parent.parent.name != "fes-" + family:
        raise FamilyError(f"{path}: the file belongs in cores/fes-{family}/fes/core.toml")
    cores = document["cores"]
    if (not isinstance(cores, list) or not cores or len(set(cores)) != len(cores)
            or any(not isinstance(core, str) or not _CORE_ID.fullmatch(core) for core in cores)):
        raise FamilyError(f"{path}: cores must be a nonempty list of distinct fes.<name> core ids")
    recipes = document["recipes"]
    if not isinstance(recipes, list) or not recipes or any(not isinstance(row, dict) for row in recipes):
        raise FamilyError(f"{path}: recipes must be a nonempty array of tables")
    named = {row.get("core_id") for row in recipes}
    if not named <= set(cores):
        raise FamilyError(f"{path}: recipes name cores the family does not list: {sorted(map(str, named - set(cores)))}")
    if set(cores) - named:
        raise FamilyError(f"{path}: listed cores have no recipe: {sorted(set(cores) - named)}")
    simulations = document["simulations"]
    if not isinstance(simulations, dict) or not simulations:
        raise FamilyError(f"{path}: simulations must name at least one simulation family")
    sims = {}
    for name, tiers in simulations.items():
        if not _NAME.fullmatch(name) or not isinstance(tiers, dict) or "full" not in tiers or set(tiers) - set(TIERS):
            raise FamilyError(f"{path}: simulations.{name} needs full and may have smoke make targets")
        sims[name] = {tier: _targets(value, f"{path}: simulations.{name}.{tier}") for tier, value in tiers.items()}
    personas = document.get("hdmi_pr_personas", [])
    if (not isinstance(personas, list) or len(set(map(str, personas))) != len(personas)
            or any(not isinstance(item, str) or not (match := _PERSONA.fullmatch(item))
                   or match.group(1) != family for item in personas)):
        raise FamilyError(f"{path}: hdmi_pr_personas must list distinct "
                          f"boards/de25nano/{family}/hdmi_pr_persona/persona_<id>.py modules")
    return {"family": family, "cores": tuple(cores), "recipes": recipes, "simulations": sims,
            "hdmi_pr_personas": tuple(personas), "fes_ref": document.get("fes_ref")}


def recipes(registry, fes_root, reader=None):
    """Every listed family's recipe rows, in list order."""
    rows = []
    for path in paths(registry, fes_root):
        rows.extend(load(path, None if reader is None else reader(path))["recipes"])
    return rows


def simulations(registry, fes_root):
    """{simulation family: {tier: make targets}} across the listed family files."""
    result = {}
    for path in paths(registry, fes_root):
        for name, tiers in load(path)["simulations"].items():
            if name in result:
                raise FamilyError(f"{path}: simulation family {name} is declared twice")
            result[name] = tiers
    return result


def hdmi_pr_personas(registry, fes_root):
    """Every listed family's HDMI+PR persona modules, as paths from sources/misteross."""
    return [module for path in paths(registry, fes_root) for module in load(path)["hdmi_pr_personas"]]
