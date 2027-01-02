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

``members`` (optional) names the machines of a family that holds several, such
as the PC family's PC/XT and 386. Each member owns the same paths a family of
that name would (``member_names``), so a machine keeps its directories.

``hdmi_pr_personas`` (optional) names the family's DE25 HDMI+PR shell persona
modules, as paths from sources/misteross under the
``boards/de25nano/<family or member>/hdmi_pr_persona/`` directory. The shell build
reads them from here and still builds every persona in one sealed project.

``[de25]`` (optional) tells the DE25 seal gate what fes would otherwise keep in
tables keyed by core id (ADR 0015: fes names no core it does not hold):
``producer``, the family's DE25 package producer; ``input_profile``, the
input review profile its packages use (``computer`` or ``scanout``); and
``signoff_bases`` (optional), its reviewed Design Assistant basis table. They
apply to every core the family lists. A family whose cores differ writes one
such table per core instead: ``[de25."fes.<name>"]``.

``advisory_recipes`` (optional) holds nextpnr rows for cores whose DE10
producer is Quartus. They have the shape of an OSS ``recipes`` row and keep the
nextpnr producer runnable as an advisory lane. Only scripts/pnr_recipe.py reads
them, so no package or image is built from one.
"""
from pathlib import Path, PurePosixPath
import re
import tomllib

_LISTED = re.compile(r"sources/misteross/cores/fes-([a-z0-9][a-z0-9-]*)/fes/core\.toml")
FIELDS = {"version", "family", "cores", "recipes", "simulations"}
OPTIONAL = {"hdmi_pr_personas", "fes_ref", "de25", "advisory_recipes", "members"}
REGISTRY = "config/core-recipes.toml"
INPUT_PROFILES = ("computer", "scanout")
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
    names = member_names(family, document.get("members", []), path)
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
                   or match.group(1) not in names for item in personas)):
        raise FamilyError(f"{path}: hdmi_pr_personas must list distinct "
                          f"boards/de25nano/<{'|'.join(names)}>/hdmi_pr_persona/persona_<id>.py modules")
    return {"family": family, "names": names, "cores": tuple(cores), "recipes": recipes, "simulations": sims,
            "advisory_recipes": _advisory(document.get("advisory_recipes", []), recipes, path),
            "hdmi_pr_personas": tuple(personas), "fes_ref": document.get("fes_ref"),
            "de25": _de25_tables(document.get("de25"), names, cores, path)}


def member_names(family, members, path="fes/core.toml"):
    """The names whose paths a family owns: its own and each member's."""
    if (not isinstance(members, list) or any(not isinstance(item, str) or not _NAME.fullmatch(item) for item in members)
            or len({family, *members}) != len(members) + 1 or "common" in members):
        raise FamilyError(f"{path}: members must list distinct lower-case machine names other than {family}")
    return (family, *members)


def _advisory(rows, recipes, path):
    quartus = {row["core_id"] for row in recipes
               if row.get("toolchain", "oss") == "quartus" and row.get("board", "de10-nano") == "de10-nano"}
    if not isinstance(rows, list) or any(not isinstance(row, dict) for row in rows):
        raise FamilyError(f"{path}: advisory_recipes must be an array of tables")
    named = [row.get("core_id") for row in rows]
    if len(set(map(str, named))) != len(named) or any(
            row.get("toolchain", "oss") != "oss" or "board" in row for row in rows):
        raise FamilyError(f"{path}: advisory_recipes must be nextpnr rows without a board, one for each core")
    if not set(map(str, named)) <= quartus:
        raise FamilyError(f"{path}: advisory_recipes need a DE10 Quartus recipe for the same core")
    return rows


def _de25_tables(document, names, cores, path):
    """{core id: its DE25 table}, from one table for every core or one table per core."""
    if document is None:
        return {}
    where = f"{path}: de25"
    if isinstance(document, dict) and document and all(key.startswith("fes.") for key in document):
        if not set(document) <= set(cores):
            raise FamilyError(f"{where} names cores the family does not list: {sorted(set(document) - set(cores))}")
        return {core: _de25(table, names, f'{where}."{core}"') for core, table in document.items()}
    table = _de25(document, names, where)
    return {core: table for core in cores}


def _de25(table, names, where):
    if not isinstance(table, dict) or not {"producer", "input_profile"} <= set(table) <= {
            "producer", "input_profile", "signoff_bases"}:
        raise FamilyError(where + " needs producer and input_profile, and may have signoff_bases")
    producer = table["producer"]
    if (not isinstance(producer, str) or not re.fullmatch(r"boards/de25nano/producers/build_[a-z0-9_]+_package\.py", producer)
            or not named_for(PurePosixPath(producer).name, names)):
        raise FamilyError(where + f".producer must be boards/de25nano/producers/build_<{'|'.join(names)}>_package.py")
    if table["input_profile"] not in INPUT_PROFILES:
        raise FamilyError(where + f".input_profile must be one of {list(INPUT_PROFILES)}")
    bases = table.get("signoff_bases")
    if bases is not None and bases not in [f"boards/de25nano/{name}/signoff_bases.py" for name in names]:
        raise FamilyError(where + f".signoff_bases must be boards/de25nano/<{'|'.join(names)}>/signoff_bases.py")
    return {"producer": producer, "input_profile": table["input_profile"], "signoff_bases": bases}


def named_for(name, names):
    """Whether a file name carries one of the names, e.g. build_spectrum_package.py for spectrum."""
    stems = {re.escape(form) for item in names for form in (item, item.replace("-", "_"))}
    return re.search(r"(^|[_-])(" + "|".join(sorted(stems)) + r")([_.-]|$)", name) is not None


def core_name(core, names):
    """The family or member name whose cores/fes-<name> holds a core: fes.pcxt-dos belongs to pcxt."""
    return max((name for name in names if core == "fes." + name or core.startswith(f"fes.{name}-")),
               key=len, default=names[0])


def recipes(registry, fes_root, reader=None):
    """Every listed family's recipe rows, in list order."""
    rows = []
    for path in paths(registry, fes_root):
        rows.extend(load(path, None if reader is None else reader(path))["recipes"])
    return rows


def advisory_recipes(registry, fes_root, reader=None):
    """{core id: its advisory nextpnr row} across the listed family files."""
    return {row["core_id"]: row for path in paths(registry, fes_root)
            for row in load(path, None if reader is None else reader(path))["advisory_recipes"]}


def simulations(registry, fes_root):
    """{simulation family: {tier: make targets}} across the listed family files."""
    result = {}
    for path in paths(registry, fes_root):
        for name, tiers in load(path)["simulations"].items():
            if name in result:
                raise FamilyError(f"{path}: simulation family {name} is declared twice")
            result[name] = tiers
    return result


def de25_cores(fes_root, reader=None):
    """{core id: the family's [de25] table} for every listed family that has one.

    ``reader`` reads a file's bytes; producers pass read_execution_data so the
    registry and family files stay outside the producer read log.
    """
    read = reader or (lambda path: Path(path).read_bytes())
    try:
        registry = tomllib.loads(read(Path(fes_root) / REGISTRY).decode("utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise FamilyError(f"cannot read {REGISTRY}: {error}") from error
    result = {}
    for path in paths(registry, fes_root):
        result.update(load(path, read(path))["de25"])
    return result


def hdmi_pr_personas(registry, fes_root):
    """Every listed family's HDMI+PR persona modules, as paths from sources/misteross."""
    return [module for path in paths(registry, fes_root) for module in load(path)["hdmi_pr_personas"]]
