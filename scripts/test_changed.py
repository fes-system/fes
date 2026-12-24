#!/usr/bin/env python3
"""Run affected software tests; --plan-only prints the exact plan without running tests."""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

import affected
import host_tests
import runtime_tests


def git(root, *args):
    return subprocess.check_output(["git", "-C", str(root), *args],
                                   env=dict(os.environ, GIT_OPTIONAL_LOCKS="0", GIT_NO_LAZY_FETCH="1"))


def revision(root, ref):
    return git(root, "rev-parse", "--verify", "--end-of-options", ref + "^{commit}").decode().strip()


def plan(root, base, head="HEAD", jobs=2, full=False):
    root = Path(root).resolve()
    if git(root, "rev-parse", "--show-toplevel").decode().strip() != str(root):
        raise ValueError("root must be the FES Git checkout root")
    if type(jobs) is not int or not 1 <= jobs <= 32:
        raise ValueError("jobs must be between 1 and 32")
    selected, current = revision(root, head), revision(root, "HEAD")
    new_branch = base == "0" * 40
    base_commit = None if new_branch else revision(root, base)
    ancestor = None if new_branch else git(root, "merge-base", base_commit, selected).decode().strip()
    paths = ["<new-branch>"] if new_branch else affected.changed_paths(root, base_commit, selected)
    local = []
    if selected == current:
        raw = (git(root, "diff", "--name-only", "--no-renames", "-z", "HEAD", "--") +
               git(root, "ls-files", "--others", "--exclude-standard", "-z"))
        local = sorted({path.decode("utf-8", "surrogateescape") for path in raw.split(b"\0") if path})
        paths += local
    impact = affected.plan(paths)
    if full:
        # Opt-in exhaustive modes for the lanes this change already selected.
        impact["test_modes"]["video"] = impact["test_modes"]["media"] = impact["lanes"]["parent"]
        impact["test_modes"]["full_race"] = impact["lanes"]["host"]
    commands = []
    def add(lane, label, cwd, argv, tools=(), files=()):
        commands.append({"lane": lane, "label": label, "cwd": cwd, "argv": argv,
                         "tools": sorted(set([argv[0], *tools])), "files": list(files)})
    for pattern in ("test_affected.py", "test_test_changed.py"):
        add("always", pattern, ".", [sys.executable, "-m", "unittest", "discover", "-s", "tests", "-p", pattern, "-v"],
            files=["tests/" + pattern])
    check = [sys.executable, "scripts/check_diff.py", "--base", base if new_branch else ancestor, "--head", selected]
    add("always", "committed whitespace", ".", check)
    if selected == current:
        add("always", "working whitespace", ".", ["git", "diff", "--check", "HEAD", "--"])
    if any(affected.embedded_menu_input(path) for path in impact["paths"]):
        add("fpga", "owned menu scanout and actual Tenfoot pixels", ".",
            [sys.executable, "sources/misteross/prototypes/embedded_control/verify_menu.py",
             *(["--allow-dirty"] if local else [])],
            tools=["go", "g++", "make", "verilator", "verilator_bin", "git"],
            files=["sources/misteross/prototypes/embedded_control/verify_menu.py",
                   "sources/misteross/prototypes/embedded_control/fes_embedded_menu_scanout.sv"])
    if impact["lanes"]["parent"]:
        modes = impact["test_modes"]
        add("parent", "parent Python regressions", ".",
            [sys.executable, "scripts/parent_tests.py",
             "--video", str(modes["video"]).lower(), "--media", str(modes["media"]).lower(),
             *(["--full"] if full else ["--paths-json", json.dumps(impact["paths"])])],
            tools=["sh"] + (["docker"] if modes["media"] else []),
            files=["scripts/parent_tests.py", "tests"])
        add("parent", "Go command inventory", ".",
            [sys.executable, "scripts/hil_go_inventory.py", "--check"],
            tools=["go"], files=["scripts/hil_go_inventory.py", "config/hil-go-consumers.json"])
        add("parent", "working-tree generated consumer consistency", ".",
            [sys.executable, "-c", "import sys; from pathlib import Path; sys.path.insert(0, 'scripts'); from consistency import check; print(check(Path('.')))"],
            tools=["go"], files=["scripts/consistency.py"])
        if any(affected.native_computer_input(path) for path in impact["paths"]):
            add("parent", "native computer transport and command failures", "platform/embedded/fesos",
                ["go", "test", "-race", "-count=1", "-timeout", "90s", "./computer/..."], tools=["go", "cc"],
                files=["go.mod"])
        if any(affected.native_sd_input(path) for path in impact["paths"]):
            add("parent", "native SD firmware lease and PIO lifecycle", "platform/embedded/fesos",
                ["go", "test", "-race", "-count=1", "-timeout", "90s", "./sdcontrol", "./sdhci", "./ext4", "./fat", "./packagestore", "./fatcheck", "./storagepolicy"],
                tools=["go", "cc", "mformat", "mcopy", "mmd", "mtype"], files=["sdcontrol/session_test.go", "sdhci/sdhci.go", "packagestore/store_test.go"])
        if any(affected.native_fabric_input(path) for path in impact["paths"]):
            add("parent", "native runtime firmware and FPGA launch integration", ".",
                [sys.executable, "platform/embedded/fesos/nativefabric/verify.py"],
                tools=["go", "cc", "c++", "verilator"],
                files=["platform/embedded/fesos/nativefabric/verify.py",
                       "platform/embedded/firmware/tests/native_rpc.cpp"])
        if any(affected.native_compatibility_input(path) for path in impact["paths"]):
            add("parent", "native Go and runtime package compatibility parity", ".",
                [sys.executable, "platform/embedded/runtime/verify_compatibility.py"],
                tools=["go", "c++"], files=["platform/embedded/runtime/verify_compatibility.py",
                    "sources/libmister-runtime/src/native/core_package.cpp"])
        if any(affected.embedded_producer_check_input(path) for path in impact["paths"]):
            add("parent", "embedded producer identity and native control integration", ".",
                [sys.executable, "platform/embedded/fesos/nativefabric/verify_producer.py",
                 *(["--allow-dirty"] if local else [])],
                tools=["go", "cc", "c++", "g++", "make", "verilator", "verilator_bin", "git"],
                files=["sources/misteross/prototypes/embedded_control/producer.py",
                       "platform/embedded/fesos/nativefabric/verify_producer.py"])
        if any(affected.embedded_board_control_check_input(path) for path in impact["paths"]):
            add("parent", "DE25 Avalon control and native integration", ".",
                [sys.executable, "sources/misteross/prototypes/de25_board_control/verify.py", "--standalone"],
                tools=["go", "cc", "c++", "g++", "make", "verilator", "verilator_bin", "git", "tclsh"],
                files=["sources/misteross/prototypes/de25_board_control/verify.py",
                       "sources/misteross/prototypes/de25_board_control/fes_de25_embedded.sv"])
    if impact["lanes"]["host"]:
        host_run = [sys.executable, "scripts/host_tests.py", "--ui-if-needed"]
        if impact["test_modes"]["full_race"]:
            host_run.append("--full")
        else:
            host_run.extend(["--paths-json", json.dumps(impact["paths"])])
        ui = host_tests.plan_ui(root, impact["paths"],
                                full=impact["test_modes"]["full_race"])
        host_tools = ["go", "cc", "make", "sh", "rg"]
        add("host", "host Go and UI tests", ".", host_run, tools=host_tools,
            files=["scripts/host_tests.py", "sources/FogCast/Makefile", "sources/FogCast/go.mod",
                   "sources/FogCast/appliance/go.mod", "sources/misteross/expansion/go.mod"])
        commands[-1]["host_ui"] = ui
    if impact["lanes"]["runtime"]:
        runtime = runtime_tests.command(impact["paths"], jobs, full)
        add("runtime", "runtime software tests", runtime["cwd"],
            runtime["argv"], tools=["c++", "ar", "nm", "c++filt", "sh", "rg"], files=["Makefile"])
    if impact["lanes"]["contracts"]:
        add("contracts", "contract schemas and generated fixtures", affected.MODULE_ROOTS["contracts"],
            ["make", "test", "PYTHON=" + sys.executable], tools=["go"], files=["Makefile"])
    if impact["lanes"]["fpga"]:
        fpga = affected.MODULE_ROOTS["fpga"]
        if any(affected.embedded_control_input(path) for path in impact["paths"]):
            add("fpga", "embedded firmware and identity/drain RTL integration", ".",
                [sys.executable, "platform/embedded/firmware/verify.py"],
                tools=["cc", "c++", "verilator"],
                files=["platform/embedded/firmware/verify.py",
                       "sources/misteross/cores/fes-common/rtl/fes_embedded_control.sv"])
        # Shared native contract/transport changes need their frame and CDC
        # oracle even before the experimental path becomes a factory recipe.
        if "coleco" in impact["cores"]:
            for target in ("sim-fes-native-video", "sim-fes-coleco-native", "sim-fes-native-socket",
                           "sim-fes-coleco-session"):
                add("fpga", target + " RTL simulation", fpga,
                    ["make", target, "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
        for pattern in affected.FPGA_SOFTWARE_TESTS:
            add("fpga", pattern, fpga,
                [sys.executable, "-m", "unittest", "discover", "-s", "tests", "-p", pattern, "-v"],
                tools=["strace"],
                files=["tests/" + pattern])
        for core in impact["cores"]:
            add("fpga", core + " RTL simulation", fpga,
                ["make", "sim-fes-" + core, "PYTHON=" + sys.executable],
                tools=["verilator", "c++"] + (["as", "objcopy", "mcopy"] if core == "pc286" else []),
                files=["Makefile"])
            if core == "pc286" and (os.getenv("PC286_WINDOWS_DISK") or os.getenv("PC286_OS2_DISK")):
                add("fpga", "PC286 private protected-mode guests", fpga,
                    [sys.executable, "-B", "scripts/pc286_guests.py"],
                    tools=["make", "verilator", "c++", "as", "objcopy"], files=["Makefile", "scripts/pc286_guests.py"])
            if core == "pcxt":
                add("fpga", "pcxt XT floppy RTL simulation", fpga,
                    ["make", "sim-fes-pcxt-fdc", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
                add("fpga", "pcxt floppy sector writer and media arbiter RTL simulation", fpga,
                    ["make", "sim-fes-pcxt-write", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
                add("fpga", "pcxt runtime floppy RTL simulation", fpga,
                    ["make", "sim-fes-pcxt-media", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
                add("fpga", "pcxt floppy mailbox RTL simulation", fpga,
                    ["make", "sim-fes-pcxt-mailbox", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
                add("fpga", "pcxt 8088 DOS boot RTL simulation", fpga,
                    ["make", "sim-fes-pcxt-dos", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++", "mformat", "mcopy"], files=["Makefile"])
            if core in ("sg1000", "sms"):
                add("fpga", core + " OSS RTL simulation", fpga,
                    ["make", "sim-fes-" + core + "-oss", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
            if core == "sg1000":
                add("fpga", "sg1000 linked ROM RTL simulation", fpga,
                    ["make", "sim-fes-sg1000-rom-link", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
                add("fpga", "sg1000 audio identity simulation", fpga,
                    ["make", "sim-fes-sg1000-gp-audio", "PYTHON=" + sys.executable],
                    tools=["verilator", "c++"], files=["Makefile"])
    return {"format": 1, "root": str(root), "base": base_commit, "head": selected,
            "checkout_head": current, "merge_base": ancestor, "local_paths": local,
            "impact": impact, "commands": commands,
            "limits": [*impact["not_run"], "platform/image packaging suite",
                       "committed-source/release validation (make check remains separate)"],
            "status": "planned"}


def preflight(result):
    missing = []
    for command in result["commands"]:
        cwd = Path(result["root"]) / command["cwd"]
        if not cwd.is_dir():
            missing.append("directory " + str(cwd))
        for name in command["files"]:
            if not any(cwd.glob(name)):
                missing.append("input " + str(cwd / name))
        for executable in command["tools"]:
            if shutil.which(executable) is None:
                missing.append("command " + executable)
    if any(command['lane'] == 'contracts' for command in result['commands']):
        for module in ('jsonschema', 'rfc3986_validator'):
            if importlib.util.find_spec(module) is None:
                missing.append('Python module ' + module + '; activate a test virtual environment and run: '
                               'python -m pip install -r sources/mister-packages/requirements-test.txt')
    if missing:
        raise ValueError("missing prerequisites: " + "; ".join(sorted(set(missing))))


def execute(result):
    if result["head"] != result["checkout_head"]:
        raise ValueError("execution requires --head to be checkout HEAD; use --plan-only for another revision")
    if revision(result["root"], "HEAD") != result["head"]:
        raise ValueError("checkout HEAD changed after planning")
    preflight(result)
    environment = dict(os.environ)
    # These are native software tests even when the shell was used to cross-build.
    # Each lane is a standalone test command; inherited parent make flags can
    # add directory chatter to nested `make -n` output and break exact recipes.
    # The selected interpreter is explicit in lane argv; an inherited relative
    # PYTHON override is invalid after changing into a component directory.
    for key in ("GOOS", "GOARCH", "GOARM", "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "GNUMAKEFLAGS", "PYTHON"):
        environment.pop(key, None)
    result["results"] = []
    with tempfile.TemporaryDirectory(prefix="fes-test-paths-") as temporary:
        for command in result["commands"]:
            argv = list(command["argv"])
            if "--paths-json" in argv:
                index = argv.index("--paths-json")
                paths_file = Path(temporary) / "paths.json"
                paths_file.write_text(argv[index + 1])
                argv[index:index + 2] = ["--paths-json-file", str(paths_file)]
            completed = subprocess.run(argv, cwd=Path(result["root"]) / command["cwd"],
                                       env=environment, stdout=sys.stderr, stderr=sys.stderr)
            result["results"].append({"label": command["label"], "lane": command["lane"], "returncode": completed.returncode})
            if completed.returncode:
                result["status"] = "failed"
                result["not_started"] = [step["label"] for step in result["commands"][len(result["results"]):]]
                return False
    result["status"] = "passed"
    return True


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="comparison ref; changes are relative to its merge base")
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--full", action="store_true",
                        help="opt-in exhaustive video/media/full-race modes for selected lanes")
    parser.add_argument("--plan-only", action="store_true")
    args = parser.parse_args(argv)
    try:
        result = plan(args.root, args.base, args.head, args.jobs, full=args.full)
        success = True if args.plan_only else execute(result)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(json.dumps({"format": 1, "status": "error", "error": str(error)}))
        return 2
    print(json.dumps(result, indent=2))
    return 0 if success else 1


if __name__ == "__main__":
    raise SystemExit(main())
