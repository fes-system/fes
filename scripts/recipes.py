"""Immutable format-2 recipe descriptors owned by the FES parent."""
from dataclasses import dataclass
import os
import keyword
import re
import shutil
import tomllib
import subprocess
from pathlib import Path

def shared_cache_root():
    """Share immutable caches across Git worktrees; allow an explicit location."""
    configured = os.environ.get("FES_CACHE_ROOT")
    if configured:
        path = Path(configured)
        if not path.is_absolute():
            raise ValueError("FES_CACHE_ROOT must be absolute")
        return path
    root = Path(__file__).resolve().parents[1]
    try:
        result = subprocess.run(["git", "-C", str(root), "rev-parse", "--path-format=absolute", "--git-common-dir"],
                                text=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    except FileNotFoundError:
        return root / "out/cache"  # Image verifier containers need no Git executable.
    if result.returncode == 0:
        common = Path(result.stdout.strip())
        if common.name == ".git":
            root = common.parent
    return root / "out/cache"


CACHE_ROOT = shared_cache_root()
# A Quartus host can keep its toolchains somewhere else than its other caches.
TOOLCHAIN_CACHE_ROOT = Path(os.environ.get("FES_CORE_TOOLCHAIN_ROOT", str(CACHE_ROOT / "misteross-toolchains")))
if not TOOLCHAIN_CACHE_ROOT.is_absolute():
    raise ValueError("FES_CORE_TOOLCHAIN_ROOT must be absolute")
ARTIFACT_CACHE_ROOT = Path(os.environ.get("FES_ARTIFACT_CACHE_ROOT", str(CACHE_ROOT / "core-packages")))
if not ARTIFACT_CACHE_ROOT.is_absolute():
    raise ValueError("FES_ARTIFACT_CACHE_ROOT must be absolute")
# FES_SOURCE_CLOSURE_AUDIT=1 makes producers record reads instead of enforcing
# the narrowed source closure. Packages built that way must never reach the
# shared artifact cache, so the bypass is honoured only when the effective
# artifact cache is a private one created by scripts/core_key_nightly.py.
AUDIT_PRIVATE_CACHE_MARKER = ".fes-closure-audit-private-cache"


def require_private_audit_cache(env=None):
    """Refuse closure audit mode unless packages go to a marked private cache."""
    env = os.environ if env is None else env
    if env.get("FES_SOURCE_CLOSURE_AUDIT") != "1":
        return
    root = ARTIFACT_CACHE_ROOT.resolve()
    if root == (CACHE_ROOT / "core-packages").resolve() or not (root / AUDIT_PRIVATE_CACHE_MARKER).is_file():
        raise ValueError(
            "FES_SOURCE_CLOSURE_AUDIT=1 is only allowed with the nightly's private artifact "
            f"cache (FES_ARTIFACT_CACHE_ROOT containing {AUDIT_PRIVATE_CACHE_MARKER}); "
            "unset it for normal builds")


try:
    from kit_types import kit_type
    import cores
except ImportError:  # loaded as scripts.recipes
    from scripts.kit_types import kit_type
    from scripts import cores

HIP_ROUTER = "HIP"
CUDA_ROUTER = "CUDA"
METAL_ROUTER = "Metal"
# Accelerator backends a P&R recipe may name. CPU is equal nextpnr evidence,
# but it is not a GPU router backend; a leased GPU must still be the device
# that ran (CPU-reference fallback stays rejected).
GPU_BACKENDS = frozenset({HIP_ROUTER, CUDA_ROUTER, METAL_ROUTER})
HIP_ARCHITECTURES = "gfx1100;gfx1201"
CUDA_ARCHITECTURES = "86"
DEFAULT_BOARD = "de10-nano"
BOARDS = (DEFAULT_BOARD, "de25-nano")

_STRIP_NAMES = frozenset({
    "CC", "CXX", "CPPFLAGS", "CFLAGS", "CXXFLAGS", "LDFLAGS",
    "LD_LIBRARY_PATH", "PKG_CONFIG_PATH", "PYTHON", "PYTHON_CONFIG",
    "MAKEFLAGS", "MFLAGS", "NINJAFLAGS", "NINJA_STATUS",
    "LD_PRELOAD", "SOURCE_DATE_EPOCH",
    "GIT_DIR", "GIT_WORK_TREE", "GIT_SSH_COMMAND",
    "TOOLCHAIN_ROOT", "TOOLCHAIN_INSTALL", "TOOLCHAIN_BUILD",
    "FES_TOOLCHAIN_CACHE_ROOT", "FES_TOOLCHAIN_ROOT",
    "CUDA_HOME", "CUDACXX", "CUDA_PATH",
    "CUDAARCHS", "HIPARCHS", "FES_TOOLCHAIN_CUDA_ARCHITECTURES",
})
_STRIP_PREFIXES = ("GIT_CONFIG_", "CCACHE_", "DISTCC_", "CMAKE_")
_HIP_IDENTITY_NAMES = frozenset({"ROCM_PATH", "HIPCC"})


@dataclass(frozen=True)
class Format2Recipe:
    """One FES format-2 production recipe."""

    core_id: str
    producer_script: str
    producer_module: str
    authenticate: str
    lock_path: str
    gpu_router: str
    hip_architectures: str
    selection_filename: str
    package_dir_env: str
    package_selection_env: str
    quartus_role: str
    pnr: dict
    cache_root: Path = TOOLCHAIN_CACHE_ROOT
    identity_version: int = 2
    producer_arguments: tuple[str, ...] = ()
    producer_options: tuple[tuple[str, object], ...] = ()
    video_profiles: tuple[str, ...] = ()
    video_part: dict | None = None
    optional: bool = False
    toolchain: str = "oss"
    front_end: str = "yosys"
    quartus: dict | None = None
    hil_check: str | None = None
    hil_kits: tuple[str, ...] = ()
    board: str = DEFAULT_BOARD


REGISTRY_PATH = Path(__file__).resolve().parents[1] / "config/core-recipes.toml"
_OPTIONAL_RECIPE_FIELDS = frozenset({
    "producer_arguments", "producer_options", "video_profiles", "video_part", "optional", "toolchain", "front_end",
    "quartus", "hil_check", "hil_kits", "board"})
# The tool that elaborates a core's logic, and the Quartus edition and device
# family pairs it permits. An OSS row elaborates with Yosys and says so by
# omission. Yosys on Pro/Agilex 5 (D3) is used by hybrid DE25 cores such as
# fes.pc386.
FRONT_ENDS = {"yosys": (("lite", "cyclonev"), ("pro", "agilex5")),
              "quartus-lite": (("lite", "cyclonev"),),
              "quartus-pro": (("pro", "agilex5"),)}
_VIDEO_ARGUMENT = {
    "--native-video-socket": ("native_video", True),
    "--video-socket": ("video_socket", True),
}
_VIDEO_OPTION = {key: flag for flag, (key, _) in _VIDEO_ARGUMENT.items()}
_VIDEO_PART_FIELDS = frozenset({"adapter", "producer", "output", "map", "shell_output", "shell_members", "placer_seed"})


def _check_video_part(table, profiles):
    """How a family's own video parts are built and checked (factory_video_parts.py)."""
    if not isinstance(table, dict) or set(table) != _VIDEO_PART_FIELDS or not profiles:
        raise ValueError("video_part needs video_profiles and exactly " + ", ".join(sorted(_VIDEO_PART_FIELDS)))
    if (not isinstance(table["adapter"], str) or not re.fullmatch(r"scripts\.[a-z0-9_]+", table["adapter"])
            or not isinstance(table["producer"], str) or not re.fullmatch(r"scripts/[a-z0-9_]+\.py", table["producer"])):
        raise ValueError("video_part adapter and producer must be scripts of the source component")
    if any(not isinstance(table[name], str) or not re.fullmatch(r"build/[a-z0-9-]+", table[name])
           for name in ("output", "shell_output")):
        raise ValueError("video_part output and shell_output must be directories in build/")
    if not isinstance(table["map"], str) or not re.fullmatch(r"fes\.[a-z0-9.-]+/[1-9][0-9]*", table["map"]):
        raise ValueError("video_part map must be a versioned socket id")
    if (not isinstance(table["shell_members"], list) or len(set(map(str, table["shell_members"]))) != len(table["shell_members"])
            or any(not isinstance(name, str) or not re.fullmatch(r"[a-z0-9-]+\.[a-z]+", name)
                   for name in table["shell_members"])):
        raise ValueError("video_part shell_members must be distinct file names")
    if type(table["placer_seed"]) is not int or table["placer_seed"] < 1:
        raise ValueError("video_part placer_seed must be a positive integer")


def align_video_producer_choice(arguments, options):
    """Keep the CLI flag and the module option as one video-socket choice."""
    arguments = list(arguments)
    options = dict(options)
    flags = [item for item in arguments if item in _VIDEO_ARGUMENT]
    option_keys = [key for key in ("native_video", "video_socket") if options.get(key) is True]
    if len(flags) > 1 or len(option_keys) > 1:
        raise ValueError("video socket choice is encoded more than once")
    if flags and option_keys:
        key, value = _VIDEO_ARGUMENT[flags[0]]
        if option_keys != [key] or options.get(key) is not value:
            raise ValueError("producer arguments and options disagree on the video socket")
        return arguments, options
    if flags:
        key, value = _VIDEO_ARGUMENT[flags[0]]
        options[key] = value
        return arguments, options
    if option_keys:
        arguments.append(_VIDEO_OPTION[option_keys[0]])
        return arguments, options
    return arguments, options
_RECIPE_FIELDS = frozenset(Format2Recipe.__dataclass_fields__) - {"cache_root"} - _OPTIONAL_RECIPE_FIELDS
_IDENTIFIER = r"[A-Za-z_][A-Za-z0-9_]*"


def _relative_path(value):
    # Validate the original spelling, before Path can normalize traversal/dots.
    return all(re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]*", part)
               and part not in (".", "..") for part in value.split("/"))


def load_recipes(path=REGISTRY_PATH, *, board=DEFAULT_BOARD, cores_path=cores.REGISTRY, fes_root=cores.ROOT):
    """Load the closed version-1 data schema; never import or execute producers.

    MiSTer ports (config/cores.toml) add one generic producer recipe each on
    their board; they pass the same checks as the registry's own rows. So do
    the rows of the in-tree native family files the registry lists in
    ``families`` (paths from ``fes_root``, ADR 0013).
    """
    if board not in BOARDS:
        raise ValueError("unknown recipe board: " + str(board))
    with Path(path).open("rb") as source:
        document = tomllib.load(source)
    if not {"version", "recipes"} <= set(document) <= {"version", "recipes", "families"}:
        raise ValueError("recipe registry requires version and recipes, and may list families")
    if type(document["version"]) is not int or document["version"] != 1:
        raise ValueError("unsupported recipe registry version")
    entries = document["recipes"]
    if not isinstance(entries, list) or not entries:
        raise ValueError("recipes must be a nonempty array of tables")
    entries = [*entries, *cores.core_family.recipes(document, fes_root)]
    if cores_path is not None:
        port_rows = cores.load(cores_path)
        if port_rows:
            quartus = cores.port_producer()
            entries = [*entries, *(cores.recipe_entry(port, quartus) for port in port_rows)]
    result = {name: {} for name in BOARDS}
    selections = {name: set() for name in BOARDS}
    environment_names = {name: set() for name in BOARDS}
    for entry in entries:
        selected_board = entry.get("board", DEFAULT_BOARD) if isinstance(entry, dict) else None
        if selected_board not in BOARDS:
            raise ValueError("unknown recipe board: " + str(selected_board))
        lane = entry.get("toolchain", "oss") if isinstance(entry, dict) else None
        if lane not in ("oss", "quartus"):
            raise ValueError("unknown recipe toolchain")
        if selected_board == "de25-nano" and lane != "quartus":
            raise ValueError("DE25 recipes require the Quartus toolchain")
        required = _RECIPE_FIELDS - ({"gpu_router", "hip_architectures", "pnr"} if lane == "quartus" else set())
        if lane == "quartus":
            required = required | {"front_end"}
        if (not isinstance(entry, dict) or not required <= set(entry)
                or set(entry) - required - _OPTIONAL_RECIPE_FIELDS):
            raise ValueError("recipe fields must exactly match the selected toolchain schema")
        if lane == "quartus":
            q = entry.get("quartus")
            if (not isinstance(q, dict) or set(q) != {"version", "seeds", "threads", "edition", "device_family"}
                    or not isinstance(q["version"], str) or not q["version"]
                    or not isinstance(q["seeds"], list) or not q["seeds"]
                    or any(type(n) is not int or n < 1 for n in q["seeds"])
                    or len(q["seeds"]) != len(set(q["seeds"]))
                    or type(q["threads"]) is not int or q["threads"] < 1):
                raise ValueError("invalid Quartus recipe")
            # The front end selects the edition and device family; the core's
            # quartus.lock holds the same pair and a producer checks them against it.
            # front_end is optional in the schema, so the string check at the
            # end of this block does not reach it.
            if not isinstance(entry.get("front_end"), str) or entry["front_end"] not in FRONT_ENDS:
                raise ValueError("unknown recipe front end")
            if (q["edition"], q["device_family"]) not in FRONT_ENDS[entry["front_end"]]:
                raise ValueError("front end, Quartus edition and device family disagree")
        else:
            if "quartus" in entry:
                raise ValueError("OSS recipe cannot declare a Quartus descriptor")
            if "front_end" in entry:
                raise ValueError("OSS recipes elaborate with Yosys and cannot name a front end")
        if type(entry.get("identity_version")) is not int or entry["identity_version"] != 2:
            raise ValueError("identity_version must be explicitly 2")
        if any(not isinstance(value, str) or not value.strip()
               or any(ord(char) < 32 or ord(char) == 127 for char in value)
               for key, value in entry.items()
               if key not in {"identity_version", "pnr"} and key not in _OPTIONAL_RECIPE_FIELDS):
            raise ValueError("recipe fields must be nonempty strings without control characters")
        entry = dict(entry)
        if lane == "oss":
            pnr = entry.get("pnr")
            if not isinstance(pnr, dict):
                raise ValueError("every recipe requires a complete pnr table")
            pnr_fields = {
                "seeds", "timing_weights", "search_weights", "critexp", "clocks",
                "freq", "qsf", "sdc", "router", "backend", "gpu_device",
                "timeout_s", "threads", "timing_allow_fail", "argv_style", "extra",
                "env", "optional_env", "unset_env", "compress_rbf",
                "detailed_timing_report", "flags",
            }
            if set(pnr) != pnr_fields:
                raise ValueError("P&R recipe fields are incomplete")
            # Which options a recipe must list depends on the nextpnr its own lock
            # pins; sources/misteross/scripts/pnr_recipe.py owns each classified
            # pin's closed option schema and validates every recipe against it.
            flags = pnr["flags"]
            if (not isinstance(flags, dict) or not flags
                    or any(not re.fullmatch(r"[a-z][a-z0-9_]*", name) for name in flags)
                    or any(type(value) not in (bool, int, float, str, list)
                           or (type(value) is list and any(not isinstance(item, str) for item in value))
                           for value in flags.values())):
                raise ValueError("invalid nextpnr option table")
            if (not all(isinstance(pnr[key], list) and pnr[key]
                        for key in ("seeds", "timing_weights", "search_weights", "clocks"))
                    or any(type(value) is not int or value < 0 for value in pnr["seeds"])
                    or any(type(value) is not int or value <= 0
                           for key in ("timing_weights", "search_weights") for value in pnr[key])
                    or type(pnr["critexp"]) is not int or pnr["critexp"] <= 0
                    or type(pnr["timeout_s"]) is not int or pnr["timeout_s"] < 0
                    or type(pnr["threads"]) is not int or pnr["threads"] <= 0
                    or type(pnr["timing_allow_fail"]) is not bool
                    or type(pnr["compress_rbf"]) is not bool
                    or type(pnr["detailed_timing_report"]) is not bool
                    or pnr["router"] != "gpu" or pnr["backend"] not in GPU_BACKENDS
                    or pnr["gpu_device"] not in ("lease", "default")
                    or pnr["argv_style"] not in ("search", "direct")
                    or not isinstance(pnr["extra"], list)
                    or not isinstance(pnr["env"], dict) or not isinstance(pnr["optional_env"], dict)
                    or not isinstance(pnr["unset_env"], list)):
                raise ValueError("invalid P&R recipe values")
            if any(not isinstance(clock, dict) or set(clock) != {"name", "mhz"}
                   or not isinstance(clock["name"], str)
                   or type(clock["mhz"]) not in (int, float) or clock["mhz"] <= 0
                   for clock in pnr["clocks"]):
                raise ValueError("invalid P&R clock entry")
            if any(not isinstance(name, str) or not isinstance(value, str)
                   for env_table in (pnr["env"], pnr["optional_env"])
                   for name, value in env_table.items()):
                raise ValueError("invalid P&R environment allowlist")
            if any(not isinstance(name, str) for name in pnr["unset_env"]):
                raise ValueError("invalid P&R unset environment list")
        else:
            entry.update(gpu_router=None, hip_architectures=None, pnr=None)
        arguments = entry.get("producer_arguments", [])
        options = entry.get("producer_options", {})
        profiles = entry.get("video_profiles", [])
        hil_check = entry.get("hil_check")
        hil_kits = entry.get("hil_kits", [])
        if (not isinstance(arguments, list) or any(not isinstance(value, str) or not value
                or any(ord(c) < 32 or ord(c) == 127 for c in value) for value in arguments)):
            raise ValueError("invalid producer arguments")
        owned_arguments = {"--root", "--package-output", "--cache-root", "--identity-version"}
        if any(argument.startswith('--') and any(owned.startswith(argument.split('=', 1)[0])
               for owned in owned_arguments) for argument in arguments):
            raise ValueError('producer arguments cannot override assembly-owned inputs')
        reserved = {"root", "repository", "revision", "tools", "execution", "identity_version", "cache_root"}
        if (not isinstance(options, dict) or any(not re.fullmatch(_IDENTIFIER, key)
                or keyword.iskeyword(key) or key in reserved
                or type(value) not in (str, bool, int)
                or (isinstance(value, str) and any(ord(c) < 32 or ord(c) == 127 for c in value))
                for key, value in options.items())):
            raise ValueError("invalid producer options")
        if profiles not in ([], ["direct", "scanlines"]):
            raise ValueError("video profiles must select direct and scanlines in order")
        if entry.get("video_part") is not None:
            _check_video_part(entry["video_part"], profiles)
        if hil_check is not None and (not isinstance(hil_check, str) or not _relative_path(hil_check)):
            raise ValueError("HIL check must be a safe repository-relative path")
        if (not isinstance(hil_kits, list) or any(not isinstance(kit, str) or kit_type(kit) is None
                                                   for kit in hil_kits)
                or len(hil_kits) != len(set(hil_kits))
                or (hil_kits and hil_check is None)):
            raise ValueError("HIL kits require a check and unique kit or kit-type identifiers")
        arguments, options = align_video_producer_choice(arguments, options)
        entry.update(producer_arguments=tuple(arguments), producer_options=tuple(sorted(options.items())),
                     video_profiles=tuple(profiles), hil_kits=tuple(hil_kits))
        core_id = entry["core_id"]
        port_recipe = entry["producer_module"] == cores.PRODUCER_MODULE
        if not (re.fullmatch(r"fes\.[a-z0-9]+(?:[._-][a-z0-9]+)*", core_id) if not port_recipe
                else cores.mister_port.CORE_ID.fullmatch(core_id) and selected_board == cores.BOARD):
            raise ValueError("invalid recipe core_id")
        for field in ("producer_script", "lock_path"):
            if not _relative_path(entry[field]):
                raise ValueError(f"invalid relative {field}")
        module = entry["producer_module"]
        parts = module.split(".")
        board_local = module.startswith("boards.de25nano.producers.")
        core_local = (len(parts) == 4 and parts[0] == "cores"
                      and parts[1] == core_id.replace(".", "_").replace("-", "_")
                      and parts[2] == "tools")
        module_path = (f"cores/{parts[1].replace('_', '-')}/tools/{parts[3]}.py"
                       if core_local else module.replace(".", "/") + ".py")
        if (not all(re.fullmatch(_IDENTIFIER, part) and not keyword.iskeyword(part) for part in parts)
                or not (module.startswith("scripts.") or board_local or core_local)
                or entry["producer_script"] != module_path):
            raise ValueError("invalid producer_module or producer_script mismatch")
        auth = entry["authenticate"]
        if not re.fullmatch(_IDENTIFIER, auth) or keyword.iskeyword(auth):
            raise ValueError("invalid authenticate identifier")
        if lane == "oss":
            if entry["gpu_router"] not in GPU_BACKENDS:
                raise ValueError("OSS gpu_router must be HIP, CUDA or Metal")
            if not re.fullmatch(r"gfx[0-9a-f]+(?:;gfx[0-9a-f]+)*", entry["hip_architectures"]):
                raise ValueError("invalid HIP architectures")
        selection = entry["selection_filename"]
        if ("/" in selection or not _relative_path(selection)
                or not selection.endswith(".package-selection.toml")):
            raise ValueError("invalid selection_filename")
        names = (entry["package_dir_env"], entry["package_selection_env"])
        if any(not re.fullmatch(r"FES_[A-Z0-9_]+_PACKAGE_(?:DIR|SELECTION)", name)
               for name in names):
            raise ValueError("invalid package environment variable")
        if not names[0].endswith("_DIR") or not names[1].endswith("_SELECTION"):
            raise ValueError("package environment variable role mismatch")
        if core_id in result[selected_board] or selection in selections[selected_board] or any(
                name in environment_names[selected_board] for name in names) or names[0] == names[1]:
            raise ValueError("duplicate core ID, selection filename or environment variable")
        if "optional" in entry and type(entry["optional"]) is not bool:
            raise ValueError("optional must be a boolean")
        result[selected_board][core_id] = Format2Recipe(**entry)
        selections[selected_board].add(selection)
        environment_names[selected_board].update(names)
    return result[board]


FORMAT2_RECIPES = load_recipes()
BOARD_FORMAT2_RECIPES = {name: load_recipes(board=name) for name in BOARDS if name != DEFAULT_BOARD}


def recipe_for(core_id, *, board=DEFAULT_BOARD):
    """Return the immutable descriptor for a supported format-2 core ID."""
    if board not in BOARDS:
        raise ValueError("unknown recipe board: " + str(board))
    selected = FORMAT2_RECIPES if board == DEFAULT_BOARD else BOARD_FORMAT2_RECIPES[board]
    try:
        return selected[core_id]
    except KeyError as error:
        supported = ", ".join(selected)
        raise ValueError(
            f"unknown format-2 recipe {core_id!r} for {board}; supported: {supported}"
        ) from error


def selected_gpu_router(recipe, *, which=None, path=None):
    """Resolve the OSS router the host can run.

    An explicit CUDA or Metal recipe is used as written. A HIP default uses
    hipcc when it is installed and nvcc otherwise, so a CUDA-only host is not
    pinned to HIP. HIP remains the reported choice when no accelerator
    compiler is on PATH, and authentication still reports that missing compiler.
    """
    if recipe.toolchain != "oss":
        return None
    if recipe.gpu_router in (CUDA_ROUTER, METAL_ROUTER):
        return recipe.gpu_router
    which = shutil.which if which is None else which
    if which("hipcc", path=path):
        return HIP_ROUTER
    if which("nvcc", path=path):
        return CUDA_ROUTER
    # Keep HIP when no accelerator compiler exists so authentication reports
    # the existing missing-hipcc error instead of silently using another lane.
    return HIP_ROUTER


def producer_environment(env=None, recipe=None):
    """Scrub caller overrides and apply the selected authenticated GPU identity."""
    recipe = recipe_for("fes.pong") if recipe is None else recipe
    mapped = os.environ.copy() if env is None else dict(env)
    require_private_audit_cache(mapped)
    for name in tuple(mapped):
        if name in _HIP_IDENTITY_NAMES:
            continue
        if name in _STRIP_NAMES or name.startswith(_STRIP_PREFIXES):
            del mapped[name]
    mapped.pop("FES_TOOLCHAIN_CACHE_ROOT", None)
    mapped.pop("FES_TOOLCHAIN_ROOT", None)
    mapped.pop("FES_TOOLCHAIN_GPU_ROUTER", None)
    mapped.pop("FES_TOOLCHAIN_HIP_ARCHITECTURES", None)
    mapped.pop("FES_TOOLCHAIN_CUDA_ARCHITECTURES", None)
    if recipe.toolchain == "oss":
        router = selected_gpu_router(recipe, path=mapped.get("PATH"))
        mapped["FES_TOOLCHAIN_GPU_ROUTER"] = router
        if router == CUDA_ROUTER:
            # The HIP list is not an input to a CUDA build; producers record it
            # as unused and take CUDA's canonical default architecture.
            mapped["FES_TOOLCHAIN_HIP_ARCHITECTURES"] = "unused"
            mapped["FES_TOOLCHAIN_CUDA_ARCHITECTURES"] = CUDA_ARCHITECTURES
        else:
            mapped["FES_TOOLCHAIN_HIP_ARCHITECTURES"] = recipe.hip_architectures
    elif recipe.toolchain == "quartus":
        edition_root = mapped.get(f"FES_QUARTUS_{recipe.quartus['edition'].upper()}_ROOTDIR")
        if edition_root:
            mapped["QUARTUS_ROOTDIR"] = edition_root
    return mapped
