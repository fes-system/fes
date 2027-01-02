"""A MiSTer port's fork: fetching it at its pin and reading fes/port.toml (ADR 0011).

A port is a fork of a MiSTer core in the fes-system organization. Its pinned
commit (config/cores.toml in fes-system/fes) must be on the fork's protected
`fes` branch. A shared fork keeps one complete project per `fes/ports/<core_id>/`.
Each project's `fes/port.toml` holds the core's catalog metadata;
the farm reads it at the pinned commit, never at a branch tip.

The fork is fetched into a bare cache repository under the toolchain cache
root and exported with `git archive` at the exact commit, so the build tree
is the pinned commit's bytes whatever the cache held before. Upstream sys/
is dropped: the FES DE25 MiSTer shell replaces it.
"""
import io
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import tarfile
import tomllib

PORT_FILE = "fes/port.toml"
PORTS = "fes/ports"
PORT_BRANCH = "fes"
SHELL_DIRECTORY = "sys"
METADATA_VERSION = 1
SHELL_INTERFACE = "fes.mister-shell"

CORE_ID = re.compile(r"^mister\.[a-z0-9][a-z0-9-]{0,62}$")
COMMIT = re.compile(r"^[0-9a-f]{40}$")
REWRITTEN = re.compile(r"FES-Upstream-Commit: ([0-9a-f]{40})")
FORK_REPO = re.compile(r"^https://github\.com/fes-system/([A-Za-z0-9_.-]{1,100})$")
UPSTREAM_REPO = re.compile(r"^https://github\.com/[A-Za-z0-9-]{1,39}/[A-Za-z0-9_.-]{1,100}$")
IDENT = re.compile(r"^[a-z][a-z0-9_.-]{0,95}$")
NAME = re.compile(r"^[a-z0-9][a-z0-9._-]{0,63}$")
PROJECT = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")
BRANCH = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$")
CORE_CLASSES = ("computer", "console", "handheld", "arcade", "utility")
STANDINGS = ("tier1", "supported", "experimental", "diagnostic")
# Catalog fields a port's metadata carries. Everything else is the farm's:
# the core id and release scope come from config/cores.toml, the licence
# expression from fes/licenses.json, the source from the pin.
TOP_FIELDS = {"version", "core_id", "project", "name", "version_label", "system", "family_id", "label",
              "description", "core_class", "standing", "upstream_repo", "mirror_branch", "credits",
              "interfaces", "media_profile", "presentation", "licence", "media", "firmware"}
REQUIRED = {"version", "core_id", "project", "system", "label", "core_class", "standing", "upstream_repo",
            "interfaces", "media_profile"}
MEDIA_FIELDS = {"extensions", "requires_media", "system_menu_label", "supports_saves", "firmware_required",
                "firmware_file", "suggested_folders"}


class PortError(ValueError):
    pass


def fork_name(repo):
    match = FORK_REPO.match(repo or "")
    if not match or match.group(1) in (".", ".."):
        raise PortError(f"port repo {repo!r} must be https://github.com/fes-system/<name>")
    return match.group(1)


def _git(*args, cwd=None, binary=False):
    result = subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True)
    return result.stdout if binary else result.stdout.decode().strip()


def fetch(repo, commit, cache_root):
    """A bare cache repository holding the fork's fes branch and commit.

    The commit must be on the fork's `fes` branch: a pin names reviewed port
    work, never a stray or force-pushed commit.
    """
    name = fork_name(repo)
    if not COMMIT.match(commit or ""):
        raise PortError("port commit must be a 40-hex commit id")
    bare = Path(cache_root) / "mister-ports" / (name + ".git")
    if not (bare / "HEAD").is_file():
        bare.parent.mkdir(parents=True, exist_ok=True)
        _git("init", "--bare", "--quiet", str(bare))
    # Keep the history for both ancestry checks. Git downloads file contents
    # on demand, so a shared fork's unrelated cores need never be fetched.
    _git("fetch", "--quiet", "--no-tags", "--filter=blob:none", repo, "+refs/heads/*:refs/fork/*", cwd=bare)
    try:
        _git("cat-file", "-e", commit + "^{commit}", cwd=bare)
    except subprocess.CalledProcessError as error:
        raise PortError(f"{repo} has no commit {commit}") from error
    branch = f"refs/fork/{PORT_BRANCH}"
    try:
        _git("merge-base", "--is-ancestor", commit, branch, cwd=bare)
    except subprocess.CalledProcessError as error:
        raise PortError(f"{commit} is not on {repo}'s {PORT_BRANCH} branch") from error
    return bare


def project_tree(bare, commit, core_id):
    """Git tree to use for both metadata and source, selected at the exact pin."""
    if not CORE_ID.fullmatch(core_id):
        raise PortError("core_id must be mister.<name>")
    layout = _git("ls-tree", "--name-only", commit, "--", PORT_FILE, PORTS, cwd=bare).splitlines()
    if PORTS not in layout:
        return commit
    if PORT_FILE in layout:
        raise PortError(f"a fork cannot have both {PORT_FILE} and {PORTS}")
    path = f"{PORTS}/{core_id}"
    entry = _git("ls-tree", commit, "--", path, cwd=bare)
    if not entry.startswith("040000 tree "):
        raise PortError(f"{path} is not a directory at {commit}")
    tree = entry.split()[2]
    # git archive otherwise silently emits an empty directory for a gitlink.
    for line in _git("ls-tree", "-r", tree, cwd=bare).splitlines():
        if not line.startswith(("100644 blob ", "100755 blob ")):
            raise PortError(f"{path} must be self-contained, found {line}")
    return tree


def read_file(bare, commit, path):
    try:
        return _git("show", f"{commit}:{path}", cwd=bare, binary=True)
    except subprocess.CalledProcessError as error:
        raise PortError(f"{path} is missing at {commit}") from error


def upstream_commit(bare, commit, mirror_branch):
    """The newest upstream commit merged into the pinned commit.

    The mirror branch is a pure copy of upstream, so the merge base of the pin
    and the mirror is the upstream commit the port last merged. A mirror whose
    history had to lose files FES may not publish has commit ids of its own:
    each of its commits ends with the upstream id it was made from.
    """
    try:
        base = _git("merge-base", commit, f"refs/fork/{mirror_branch}", cwd=bare)
    except subprocess.CalledProcessError as error:
        raise PortError(f"pin shares no history with the {mirror_branch} mirror") from error
    last = _git("log", "-1", "--format=%B", base, cwd=bare).splitlines()[-1:]
    rewritten = REWRITTEN.fullmatch(last[0]) if last else None
    return rewritten[1] if rewritten else base


def export(bare, commit, destination):
    """The pinned commit's tree at destination, without upstream sys/."""
    destination = Path(destination)
    if destination.exists():
        raise PortError(f"{destination} already exists")
    archive = _git("archive", "--format=tar", commit, cwd=bare, binary=True)
    destination.mkdir(parents=True)
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        for member in tar.getmembers():
            parts = PurePosixPath(member.name).parts
            if not parts or parts[0] == SHELL_DIRECTORY or member.name == "pax_global_header":
                continue
            if member.name.startswith("/") or ".." in parts:
                raise PortError(f"unsafe path {member.name} in fork archive")
            if not (member.isfile() or member.isdir()):
                # Symlinks and devices could point outside the tree.
                raise PortError(f"{member.name}: only regular files and directories are allowed in a port")
            tar.extract(member, destination, filter="data")
    return destination


def remove_tree(path):
    shutil.rmtree(path, ignore_errors=True)


def _text(value, field, limit, *, required=False, multiline=False):
    if value is None:
        if required:
            raise PortError(f"{field} is required")
        return ""
    if not isinstance(value, str) or len(value.encode()) > limit:
        raise PortError(f"{field} must be text of at most {limit} bytes")
    if required and not value.strip():
        raise PortError(f"{field} must not be empty")
    for char in value:
        if (ord(char) < 32 and not (multiline and char in "\n\t")) or 0x7F <= ord(char) <= 0x9F:
            raise PortError(f"{field} contains a control character")
    return value


def parse_metadata(raw, *, core_id=None):
    """fes/port.toml, validated. core_id, when given, must match the registry row."""
    try:
        data = tomllib.loads(raw.decode() if isinstance(raw, bytes) else raw)
    except (tomllib.TOMLDecodeError, UnicodeDecodeError) as error:
        raise PortError(f"{PORT_FILE}: {error}") from error
    unknown = sorted(set(data) - TOP_FIELDS)
    if unknown:
        raise PortError(f"{PORT_FILE}: unknown fields {', '.join(unknown)}")
    missing = sorted(REQUIRED - set(data))
    if missing:
        raise PortError(f"{PORT_FILE}: missing {', '.join(missing)}")
    if data["version"] != METADATA_VERSION:
        raise PortError(f"{PORT_FILE}: version must be {METADATA_VERSION}")
    if not CORE_ID.match(str(data["core_id"])):
        raise PortError("core_id must be mister.<name>")
    if core_id is not None and data["core_id"] != core_id:
        raise PortError(f"fes/port.toml names {data['core_id']}, the registry {core_id}")
    if not PROJECT.match(str(data["project"])):
        raise PortError("project must be the Quartus project name")
    if not IDENT.match(str(data["system"])):
        raise PortError("invalid system")
    if not NAME.match(str(data.get("family_id", data["system"]))):
        raise PortError("invalid family_id")
    _text(data["label"], "label", 128, required=True)
    _text(data.get("name"), "name", 128)
    _text(data.get("description"), "description", 2048)
    if data["core_class"] not in CORE_CLASSES:
        raise PortError("invalid core_class")
    if data["standing"] not in STANDINGS:
        raise PortError("invalid standing")
    if not UPSTREAM_REPO.match(str(data["upstream_repo"])) or str(data["upstream_repo"]).rsplit("/", 1)[1] in (".", ".."):
        raise PortError("upstream_repo must be https://github.com/<owner>/<repo>")
    if not BRANCH.match(str(data.get("mirror_branch", "master"))):
        raise PortError("invalid mirror_branch")
    credits = data.get("credits", [])
    if not isinstance(credits, list) or len(credits) > 32:
        raise PortError("credits must be a list of at most 32 lines")
    for credit in credits:
        _text(credit, "credit", 128, required=True)
    interfaces = data["interfaces"]
    seen = set()
    if not isinstance(interfaces, list):
        raise PortError("interfaces must be an array of tables")
    for interface in interfaces:
        if (not isinstance(interface, dict) or set(interface) != {"id", "major", "minor"}
                or not IDENT.match(str(interface["id"])) or interface["id"] in seen
                or type(interface["major"]) is not int or not 1 <= interface["major"] <= 65535
                or type(interface["minor"]) is not int or not 0 <= interface["minor"] <= 65535):
            raise PortError("each interface is a unique {id, major, minor}")
        seen.add(interface["id"])
    if SHELL_INTERFACE not in seen:
        raise PortError(f"a port declares the {SHELL_INTERFACE} interface it was built for")
    media = data["media_profile"]
    if not isinstance(media, dict) or set(media) - MEDIA_FIELDS:
        raise PortError("media_profile has unknown fields")
    presentation = data.get("presentation")
    if presentation is not None and not isinstance(presentation, dict):
        raise PortError("presentation must be a table")
    licence = data.get("licence", {})
    if not isinstance(licence, dict) or set(licence) - {"default", "overrides"}:
        raise PortError("licence is a table of default and overrides")
    if "media" in data or "firmware" in data:
        try:
            from . import core_package as format6_slots
        except ImportError:
            import core_package as format6_slots
        if "media" in data:
            format6_slots.validate_media(data["media"], PortError)
        if "firmware" in data:
            format6_slots.validate_firmware(data["firmware"], PortError)
    return data


def shell_major(metadata):
    return next(i["major"] for i in metadata["interfaces"] if i["id"] == SHELL_INTERFACE)


def validate_tree(tree, *, core_id=None):
    """A fork checkout's port metadata, checked as the farm will read it."""
    tree = Path(tree)
    path = tree / PORT_FILE
    if not path.is_file():
        raise PortError(f"{PORT_FILE} is missing; run make port-init")
    metadata = parse_metadata(path.read_bytes(), core_id=core_id)
    for required in (metadata["project"] + ".sv", "files.qip"):
        if not (tree / required).is_file():
            raise PortError(f"{required} is missing")
    todo = sorted(field for field in ("system", "family_id", "label") if metadata.get(field) == "todo")
    if todo:
        raise PortError("fill in " + ", ".join(todo) + f" in {PORT_FILE}")
    return metadata


def shared_projects(tree):
    """Check all projects in a shared fork checkout for CI, including their directory names."""
    tree = Path(tree)
    ports = tree / PORTS
    if (tree / PORT_FILE).exists():
        raise PortError(f"a fork cannot have both {PORT_FILE} and {PORTS}")
    if (tree / "fes").is_symlink() or ports.is_symlink() or not ports.is_dir():
        raise PortError(f"{PORTS} must be a directory")
    projects = sorted(ports.iterdir())
    if not projects:
        raise PortError(f"{PORTS} is empty")
    for project in projects:
        if not CORE_ID.fullmatch(project.name) or not project.is_dir() or project.is_symlink():
            raise PortError(f"expected a project directory at {PORTS}/{project.name}")
        if any(path.is_symlink() for path in project.rglob("*")):
            raise PortError(f"{project} must be self-contained, found a symlink")
        validate_tree(project, core_id=project.name)
    return projects


if __name__ == "__main__":
    import argparse
    import sys
    parser = argparse.ArgumentParser(description="Check a port fork's fes/port.toml.")
    parser.add_argument("command", choices=("validate", "validate-shared"))
    parser.add_argument("--tree", default=".")
    args = parser.parse_args()
    try:
        if args.command == "validate-shared":
            for project in shared_projects(args.tree):
                print(project)
        else:
            data = validate_tree(args.tree)
            print(f"{data['core_id']}: {PORT_FILE} ok")
    except PortError as error:
        print("port:", error, file=sys.stderr)
        sys.exit(1)
