"""Assemble a native core family repository into a fes tree (ADR 0013).

A family repository mirrors the sources/misteross paths it owns and carries
its contract with fes in ``fes/core.toml`` (docs/native-core-repos.md). This
tool puts one family back into a fes tree, so the family's producers,
simulations and tests run unchanged:

1. read the family repository at its pinned commit and check ``fes/core.toml``
   (it must pin ``fes_ref``);
2. export fes at ``fes_ref`` (``git archive`` of a local fes repository);
3. copy the family's files into ``sources/misteross``, refusing any path
   outside the family's own roots, any path fes already has, links and
   submodules;
4. place ``fes/core.toml`` at ``cores/fes-<family>/fes/core.toml`` and
   ``fes/core.mk`` at ``cores/fes-<family>/core.mk`` (the misteross Makefile
   includes every ``cores/*/core.mk``);
5. list the family file in the recipe registry's ``families``, so its recipes
   and simulations are read like an in-tree family's.

The output also gets ``native-core-assembly.json`` naming the repository,
commit and ``fes_ref``: what a farm cell for the family is built from. The
output is then made a Git checkout with one deterministic commit (author and
date fixed, message naming the family commit and ``fes_ref``) and ``origin``
set to the family repository, so the producers' clean-source and provenance
checks run on it unchanged. The same family commit and ``fes_ref`` always give
the same assembled commit.
"""
import argparse
import io
import json
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import tomllib

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parent))

import cores

core_family = cores.core_family

MISTEROSS = "sources/misteross"
REGISTRY = "config/core-recipes.toml"
RECORD = "native-core-assembly.json"
CONTRACT = "fes/core.toml"
MAKEFILE = "fes/core.mk"
SMOKE_ROM = "cores/fes-{family}/fes/smoke.rom"
# Repository files that are not part of the fes tree and are not copied.
IGNORED = re.compile(r"(README[^/]*|LICEN[CS]E[^/]*|COPYING[^/]*|NOTICE[^/]*|AGENTS\.md|CLAUDE\.md|"
                     r"\.gitignore|\.gitattributes|\.github/.*)")
_COMMIT = re.compile(r"[0-9a-f]{40}")
_REGULAR = {"100644", "100755"}


class AssemblyError(ValueError):
    """The family repository cannot be assembled into the fes tree."""


def _git(*args, cwd, data=False):
    result = subprocess.run(["git", *args], cwd=cwd, capture_output=True, check=False)
    if result.returncode != 0:
        raise AssemblyError(f"git {' '.join(args)}: {result.stderr.decode(errors='replace').strip()}")
    return result.stdout if data else result.stdout.decode()


def _named_for(name, family):
    """A file name that names the family, e.g. build_spectrum_package.py for spectrum."""
    stems = {re.escape(family), re.escape(family.replace("-", "_"))}
    return re.search(r"(^|[_-])(" + "|".join(sorted(stems)) + r")([_.-]|$)", name) is not None


def owned(path, family):
    """Whether a family repository may supply this sources/misteross path."""
    parts = PurePosixPath(path).parts
    if len(parts) >= 3 and parts[:2] == ("cores", "fes-" + family):
        # The contract and make files arrive from fes/ only.
        return parts[2:] not in (("fes", "core.toml"), ("core.mk",))
    if len(parts) >= 4 and parts[0] == "boards" and parts[2] == family:
        return True
    if len(parts) == 4 and parts[0] == "boards" and parts[2] == "producers":
        return _named_for(parts[3], family)
    if len(parts) == 2 and parts[0] in ("scripts", "tests"):
        return _named_for(parts[1], family)
    return False


def _repository(repo):
    """A local repository path made absolute; URLs and scp-style remotes as given."""
    text = str(repo)
    if "://" not in text and not re.match(r"[^/]+@[^/:]+:", text) and Path(text).exists():
        return str(Path(text).resolve())
    return text


def _commit_output(output, repo, commit, fes_ref):
    """Make output a checkout with one deterministic commit and origin = the family repository."""
    when = "1970-01-01T00:00:00+0000"
    env = {"GIT_AUTHOR_NAME": "FES native core assembly", "GIT_AUTHOR_EMAIL": "assembly@fes-system.org",
           "GIT_COMMITTER_NAME": "FES native core assembly", "GIT_COMMITTER_EMAIL": "assembly@fes-system.org",
           "GIT_AUTHOR_DATE": when, "GIT_COMMITTER_DATE": when, "GIT_CONFIG_NOSYSTEM": "1",
           "GIT_CONFIG_GLOBAL": "/dev/null", "PATH": "/usr/bin:/bin:/usr/local/bin"}
    for args in (("init", "-q", "-b", "assembly", "."), ("add", "-A", "-f", "."),
                 ("commit", "-q", "--no-gpg-sign", "-m", f"Assemble {repo} {commit} on fes {fes_ref}"),
                 ("remote", "add", "origin", repo)):
        result = subprocess.run(["git", *args], cwd=output, env=env, capture_output=True, check=False)
        if result.returncode != 0:
            raise AssemblyError(f"git {args[0]} in output: {result.stderr.decode(errors='replace').strip()}")
    return _git("rev-parse", "HEAD", cwd=output).strip()


def _family_tree(repo, commit, work):
    """Fetch repo at commit into work; return {path: mode} of its tree."""
    if not _COMMIT.fullmatch(commit):
        raise AssemblyError("family commit must be a 40-hex commit")
    _git("init", "-q", str(work), cwd=work.parent)
    _git("fetch", "-q", "--depth", "1", str(repo), commit, cwd=work)
    listing = _git("ls-tree", "-r", "-z", "--full-tree", commit, cwd=work)
    tree = {}
    for entry in filter(None, listing.split("\0")):
        meta, path = entry.split("\t", 1)
        mode = meta.split()[0]
        if mode not in _REGULAR:
            raise AssemblyError(f"{path}: links and submodules are not allowed in a family repository")
        tree[path] = mode
    return tree


def blob(work, commit, path):
    return _git("cat-file", "blob", f"{commit}:{path}", cwd=work, data=True)


def _export_fes(fes, ref, output):
    if not _COMMIT.fullmatch(ref):
        raise AssemblyError("fes_ref must be a 40-hex commit")
    archive = _git("archive", "--format=tar", ref, cwd=fes, data=True)
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        tar.extractall(output, filter="tar")


def _list_family(registry_path, listed):
    """Add the family file to the registry's families list, keeping the file's text."""
    text = registry_path.read_text(encoding="utf-8")
    document = tomllib.loads(text)
    families = document.get("families", [])
    if listed in families:
        raise AssemblyError(f"{REGISTRY} already lists {listed}")
    entry = json.dumps(listed)
    match = re.search(r"^families = \[([^\n#\]]*)\]", text, re.M)
    if match:
        inner = match.group(1).strip().removesuffix(",").rstrip()
        text = text[:match.start()] + f"families = [{inner + ', ' if inner else ''}{entry}]" + text[match.end():]
    elif block := re.search(r"^families = \[[ \t]*(?:#.*)?\n((?:.*\n)*?)^[ \t]*\]", text, re.M):
        # Keep comments and spacing in the registry. Family paths cannot
        # contain '#', so the final value ends before any inline comment.
        rows = block.group(1).splitlines(keepends=True)
        for i in reversed(range(len(rows))):
            value = rows[i].partition("#")[0].rstrip()
            if value:
                if not value.endswith(","):
                    rows[i] = value + "," + rows[i][len(value):]
                break
        rows.append(f"    {entry},\n")
        text = text[:block.start(1)] + "".join(rows) + text[block.end(1):]
    elif "families" not in document:
        version = re.compile(r"^version = 1$", re.M).search(text)
        if version is None:
            raise AssemblyError(f"{REGISTRY} has no top-level version line")
        text = text[:version.end()] + f"\nfamilies = [{entry}]" + text[version.end():]
    else:
        raise AssemblyError(f"{REGISTRY}: unsupported families array layout")
    if tomllib.loads(text) != {**document, "families": [*families, listed]}:
        raise AssemblyError(f"{REGISTRY}: could not add {listed} to families")
    registry_path.write_text(text, encoding="utf-8")


def read_family(repo, commit, work):
    """Fetch the family repository at commit into work and check it.

    Returns (tree, family): the repository's {path: mode} and the checked
    contract from fes/core.toml, with ``family["files"]`` mapping each copied
    repository path to its sources/misteross path.
    """
    tree = _family_tree(_repository(repo), commit, work)
    if CONTRACT not in tree:
        raise AssemblyError(f"family repository has no {CONTRACT}")
    contract = blob(work, commit, CONTRACT)
    family_name = tomllib.loads(contract.decode("utf-8")).get("family")
    if not isinstance(family_name, str) or not re.fullmatch(r"[a-z0-9][a-z0-9-]*", family_name):
        raise AssemblyError(f"{CONTRACT}: family must be a lower-case name")
    target = f"cores/fes-{family_name}/fes/core.toml"
    try:
        family = core_family.load(Path(MISTEROSS) / target, contract)
    except core_family.FamilyError as error:
        raise AssemblyError(str(error)) from error
    if family["fes_ref"] is None:
        raise AssemblyError(f"{CONTRACT}: a family repository must pin fes_ref")

    files = {}
    for path in sorted(tree):
        if path in (CONTRACT, MAKEFILE) or IGNORED.fullmatch(path):
            continue
        if not owned(path, family_name):
            raise AssemblyError(f"{path}: outside the {family_name} family's roots (docs/native-core-repos.md)")
        files[path] = path
    files[CONTRACT] = target
    if MAKEFILE in tree:
        files[MAKEFILE] = f"cores/fes-{family_name}/core.mk"
    return tree, dict(family, family=family_name, target=target, files=files)


def assemble(fes, repo, commit, output):
    """Assemble the family repository at commit into a fresh fes tree at output."""
    fes, output, repo = Path(fes).resolve(), Path(output).resolve(), _repository(repo)
    if output.exists() and any(output.iterdir()):
        raise AssemblyError(f"{output}: output must be absent or empty")
    with tempfile.TemporaryDirectory(prefix="native-core-") as scratch:
        work = Path(scratch) / "family"
        work.mkdir()
        tree, family = read_family(repo, commit, work)
        family_name, target, files = family["family"], family["target"], family["files"]

        output.mkdir(parents=True, exist_ok=True)
        _export_fes(fes, family["fes_ref"], output)
        root = output / MISTEROSS
        clashes = [dest for dest in files.values() if (root / dest).exists() or (root / dest).is_symlink()]
        if clashes:
            shutil.rmtree(output)
            raise AssemblyError(f"fes at {family['fes_ref']} already has: {', '.join(sorted(clashes))}")
        for source, dest in files.items():
            path = root / dest
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(blob(work, commit, source))
            if tree[source] == "100755":
                path.chmod(0o755)
        _list_family(output / REGISTRY, f"{MISTEROSS}/{target}")
    record = {"repository": repo, "commit": commit, "family": family_name,
              "fes_ref": family["fes_ref"], "files": sorted(files.values())}
    (output / RECORD).write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    record["assembled_commit"] = _commit_output(output, repo, commit, family["fes_ref"])
    return record


def smoke_rom(package, scratch):
    """The ROM image the kit smoke uploads for a sealed native package, or None.

    A family whose real ROM is the user's can keep a free image of its own at
    SMOKE_ROM. It comes from the commit in the package's [source] table, so it
    is the one that belongs to the packaged core. An image smaller than the
    core's ROM is repeated to fill it.
    """
    with tarfile.open(package) as archive:
        manifest = tomllib.loads(archive.extractfile("manifest.toml").read().decode("utf-8"))
    source, rom = manifest.get("source", {}), manifest.get("rom")
    prefix = cores.NATIVE_REPOSITORY.format(family="")
    if rom is None or not source.get("repository", "").startswith(prefix):
        return None
    work = Path(scratch) / "family"
    work.mkdir()
    tree, family = read_family(source["repository"], source["revision"], work)
    core, path = manifest["core"]["id"], SMOKE_ROM.format(family=family["family"])
    if core not in family["cores"]:
        raise AssemblyError(f"{source['repository']} at {source['revision']} does not list {core}")
    if path not in tree:
        return None
    image = blob(work, source["revision"], path)
    if not image or rom["source_size"] % len(image):
        raise AssemblyError(f"{path}: {len(image)} bytes do not fill the {rom['source_size']} byte ROM of {core}")
    return image * (rom["source_size"] // len(image))


def simulation_matrix(pinned, ci_families, tier="full"):
    """Nightly simulation jobs for the pinned families: one row per make target.

    Each row names the family repository and commit to assemble and the
    simulation family (a key of the family's ``[simulations]``) that the
    nightly receipt reports. A simulation family name that fes itself also
    declares is refused, so a receipt key always has one owner.
    """
    rows, owners = [], {}
    with tempfile.TemporaryDirectory(prefix="native-sims-") as scratch:
        for native in pinned:
            work = Path(scratch) / native.family
            work.mkdir()
            _, family = read_family(native.repo, native.commit, work)
            if family["family"] != native.family:
                raise AssemblyError(f"{native.repo} declares family {family['family']!r}, not {native.family!r}")
            for name, tiers in sorted(family["simulations"].items()):
                if name in ci_families or name in owners:
                    raise AssemblyError(f"simulation family {name} of {native.family} is also declared by "
                                        f"{owners.get(name, 'fes')}")
                owners[name] = native.family
                for target in tiers.get(tier, tiers["full"]):
                    rows.append({"family": native.family, "repo": native.repo, "commit": native.commit,
                                 "simulation": name, "target": target})
    return rows


def ci_plan(repo, commit):
    """What a family repository's own CI runs: its smoke simulations and its Python tests.

    Returns {"family", "fes_ref", "smoke": [{simulation, target}], "tests":
    [unittest module names under sources/misteross]}.
    """
    with tempfile.TemporaryDirectory(prefix="native-ci-") as scratch:
        work = Path(scratch) / "family"
        work.mkdir()
        _, family = read_family(repo, commit, work)
    smoke = [{"simulation": name, "target": target}
             for name, tiers in sorted(family["simulations"].items())
             for target in tiers.get("smoke", tiers["full"])]
    tests = sorted(PurePosixPath(dest).with_suffix("").as_posix().replace("/", ".")
                   for dest in family["files"].values()
                   if re.fullmatch(r"tests/test_[A-Za-z0-9_]+\.py", dest))
    return {"family": family["family"], "fes_ref": family["fes_ref"], "smoke": smoke, "tests": tests}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest="command", required=True)
    run = sub.add_parser("assemble", help="assemble a family repository into a fes tree")
    run.add_argument("--fes", type=Path, default=cores.ROOT, help="local fes repository holding fes_ref")
    run.add_argument("--repo", required=True, help="family repository URL or path")
    run.add_argument("--commit", required=True, help="40-hex family commit")
    run.add_argument("--output", type=Path, required=True, help="absent or empty directory for the tree")
    plan = sub.add_parser("ci-plan", help="a family repository's CI jobs at one commit (JSON)")
    plan.add_argument("--repo", required=True, help="family repository URL or path")
    plan.add_argument("--commit", required=True, help="40-hex family commit")
    smoke = sub.add_parser("smoke-rom", help="write the kit smoke's ROM for a sealed package, if its family has one")
    smoke.add_argument("--package", type=Path, required=True, help="sealed .fcore")
    smoke.add_argument("--output", type=Path, required=True, help="ROM file; not written when there is none")
    sims = sub.add_parser("simulations", help="nightly simulation jobs for the pinned families (JSON)")
    sims.add_argument("--registry", type=Path, default=cores.REGISTRY, help="config/cores.toml")
    args = parser.parse_args(argv)
    try:
        if args.command == "ci-plan":
            print(json.dumps(ci_plan(args.repo, args.commit), sort_keys=True))
            return 0
        if args.command == "smoke-rom":
            with tempfile.TemporaryDirectory(prefix="native-smoke-rom-") as scratch:
                image = smoke_rom(args.package, scratch)
            if image is not None:
                args.output.write_bytes(image)
            return 0
        if args.command == "simulations":
            sys.path.insert(0, str(cores.ROOT))
            from scripts.ci_simulations import TARGETS
            print(json.dumps(simulation_matrix(cores.natives(args.registry), set(TARGETS)), sort_keys=True))
            return 0
        record = assemble(args.fes, args.repo, args.commit, args.output)
    except (AssemblyError, ValueError) as error:
        print(f"native_core: {error}", file=sys.stderr)
        return 1
    print(json.dumps(record, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
