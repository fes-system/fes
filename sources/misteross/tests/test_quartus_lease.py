"""The Quartus lease (scripts/quartus_tools.py) and the rule that every Quartus
invocation in the repository takes it.

The static half scans every tracked script for a leased Quartus program that
could run without the lease; each rule has a constructed counterexample here
that the scan must catch. The runtime half checks the slots, the inheritance
from flock(1) and from a leasing parent, and the audit hook that refuses an
unleased licensed Quartus program.
Threat model (Deano's ruling, 21 Nov 2026: "Yes, scope it"). The static guard
catches accidental omissions in reviewed repository code: a script that runs
or names a Quartus program the way code here is actually written (literal
names, adjacent or completed literals, aliased imports, shell commands and
their usual wrappers) without reaching the lease. It does not try to defeat
deliberate obfuscation (names assembled from arbitrary fragments, launches
hidden behind dead code or indirection built to evade it); no text or AST scan
can. At run time the audit hook, installed in every process that imports
quartus_tools, refuses a licensed Quartus program without its lease however
its name was built, and refuses any shell command word it cannot resolve
unless both editions' leases are held.
"""
import ast
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import textwrap
import threading
import time
import tomllib
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
REPO = MISTEROSS.parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import quartus_tools as qt  # noqa: E402

# Quartus programs that need a slot. quartus_pfg, quartus_cpf and quartus_pgm
# convert or program an existing bitstream in seconds and a few hundred MB, so
# they are not leased (the same set quartus_tools.QUARTUS_PROGRAM leaves out).
# The same program set the runtime hook leases (one list, in quartus_tools).
LEASED = re.compile(r"\bquartus_(" + "|".join(qt.LEASED_PROGRAMS) + r")\b(?!_)")
LAUNCH = re.compile(r"subprocess\.|\bPopen\(|os\.exec|os\.system\(|os\.spawn|os\.posix_spawn")
PROBE = re.compile(r"^\s*(--version|-v|--help|-h)\b")

# The DE25 archive consumers that declared the vendor requirement at the
# reviewed PR head. Keep this set as a floor when the AST scanner evolves.
DE25_VENDOR_DECLARATION_FLOOR = frozenset("""
boards/de25nano/atari-st/build.py
boards/de25nano/c64/build.py
boards/de25nano/combined/build.py
boards/de25nano/display/build.py
boards/de25nano/hps/build.py
boards/de25nano/link-proof/build.py
boards/de25nano/machine/board.py
boards/de25nano/pc386/build.py
boards/de25nano/pcxt/build.py
boards/de25nano/producers/build_atari_st_package.py
boards/de25nano/producers/build_c64_package.py
boards/de25nano/producers/build_machine_package.py
boards/de25nano/producers/build_menu_package.py
boards/de25nano/producers/build_pc386_package.py
boards/de25nano/producers/build_pcxt_package.py
boards/de25nano/producers/build_ramtest_package.py
boards/de25nano/producers/build_zx81_package.py
boards/de25nano/producers/review_audio_clocks.py
boards/de25nano/ramtest/build.py
boards/de25nano/ramtest_managed/build.py
boards/de25nano/scanout/build.py
boards/de25nano/zx81-hps/build.py
boards/de25nano/zx81/build.py
prototypes/de25_board_control/build.py
""".split())


def _imports_build_machine_package(path: Path, tree: ast.AST) -> bool:
    """Whether AST imports resolve to the shared DE25 machine producer."""
    target = ("boards", "de25nano", "producers", "build_machine_package")
    package = path.relative_to(MISTEROSS).with_suffix("").parts[:-1]
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            if any(tuple(alias.name.split(".")) == target for alias in node.names):
                return True
        elif isinstance(node, ast.ImportFrom):
            if node.level:
                keep = len(package) - node.level + 1
                base = package[:keep]
            else:
                base = ()
            if node.module:
                base += tuple(node.module.split("."))
            if base == target or any(base + (alias.name,) == target for alias in node.names):
                return True
    return False


def _de25_archive_consumers() -> set[str]:
    """DE25 modules that parse a vendor archive or import its shared producer."""
    roots = (MISTEROSS / "boards/de25nano", MISTEROSS / "prototypes/de25_board_control")
    found = set()
    for root in roots:
        for path in sorted(root.rglob("*.py")):
            tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
            takes_archive = any(
                isinstance(node, ast.Call)
                and isinstance(node.func, ast.Attribute)
                and node.func.attr == "add_argument"
                and any(isinstance(arg, ast.Constant) and arg.value == "--vendor-archive"
                        for arg in node.args)
                for node in ast.walk(tree)
            )
            if takes_archive or _imports_build_machine_package(path, tree):
                found.add(path.relative_to(MISTEROSS).as_posix())
    return found


# ---------------------------------------------------------------------------
# Static rule
# ---------------------------------------------------------------------------

def _definition_time(node: ast.AST) -> list[ast.AST]:
    """What runs when a def or lambda is evaluated: decorators, defaults and
    annotations, not the body."""
    if isinstance(node, ast.Lambda):
        return [*node.args.defaults, *[d for d in node.args.kw_defaults if d is not None]]
    args = node.args
    annotations = [a.annotation for a in (*args.posonlyargs, *args.args, *args.kwonlyargs,
                                          *([args.vararg] if args.vararg else []),
                                          *([args.kwarg] if args.kwarg else [])) if a.annotation is not None]
    return [*node.decorator_list, *args.defaults, *[d for d in args.kw_defaults if d is not None],
            *annotations, *([node.returns] if node.returns is not None else [])]


def _module_level(tree: ast.AST):
    """The nodes that certainly run when the module is imported: not function
    bodies, and not the branches of if/while/for/match (`if TYPE_CHECKING:`,
    `if False:`), anything in a try but its finally, or a with body (an
    exception it suppresses may cut it short), which may not. A def's
    decorators, defaults and annotations run; its body does not."""
    pending = [tree]
    while pending:
        node = pending.pop()
        yield node
        if isinstance(node, (ast.Try, getattr(ast, "TryStar", ast.Try))):
            # Only finally runs for certain: any statement of the body may
            # raise before a later one, and handlers and else depend on it.
            pending.extend(node.finalbody)
            continue
        if isinstance(node, (ast.With, ast.AsyncWith)):
            # The context expressions run; the body may be cut short by an
            # exception the context manager suppresses.
            pending.extend(item.context_expr for item in node.items)
            continue
        for child in ast.iter_child_nodes(node):
            if isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda)):
                pending.extend(_definition_time(child))
                continue
            if isinstance(child, (ast.If, ast.While, ast.For, ast.AsyncFor, ast.Match, ast.IfExp)):
                continue
            pending.append(child)


def _imports(path: Path, roots: tuple[Path, ...]) -> set[Path]:
    """In-repo modules importing path imports, or loads by a literal file path."""
    try:
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
    except (SyntaxError, UnicodeDecodeError):
        return set()
    return _imports_tree(tree, path, roots)


def _imports_tree(tree: ast.AST, path: Path, roots: tuple[Path, ...]) -> set[Path]:

    def module(dotted: str, base: tuple[Path, ...]) -> list[Path]:
        parts = dotted.split(".")
        found = []
        for root in base:
            for candidate in (root.joinpath(*parts).with_suffix(".py"), root.joinpath(*parts, "__init__.py")):
                if candidate.is_file():
                    found.append(candidate)
        return found

    # A module that loads files by path (importlib's spec_from_file_location,
    # runpy.run_path) may load any .py path literal it names outside a
    # docstring. A module that loads nothing by path imports only by name.
    loads_by_path = any(isinstance(node, ast.Attribute) and node.attr in ("spec_from_file_location", "run_path")
                        or isinstance(node, ast.Name) and node.id in ("spec_from_file_location", "run_path")
                        for node in ast.walk(tree))
    docstrings = {id(body[0].value) for body in
                  (getattr(node, "body", None) for node in ast.walk(tree))
                  if isinstance(body, list) and body and isinstance(body[0], ast.Expr)
                  and isinstance(body[0].value, ast.Constant)}
    result = set()
    for node in _module_level(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                result.update(module(alias.name, roots))
        elif isinstance(node, ast.ImportFrom):
            base = roots if node.level == 0 else (path.parents[node.level - 1],)
            if node.module:
                result.update(module(node.module, base))
            for alias in node.names:
                result.update(module(f"{node.module}.{alias.name}" if node.module else alias.name, base))
        elif (loads_by_path and isinstance(node, ast.Constant) and id(node) not in docstrings
              and isinstance(node.value, str) and node.value.endswith(".py")
              and len(node.value) < 200 and "\n" not in node.value):
            literal = node.value
            candidates = ([root / literal for root in roots] if "/" in literal
                          else [path.parent / literal, path.parent.parent / literal])
            result.update(candidate for candidate in candidates if candidate.is_file())
    return {candidate.resolve() for candidate in result}


# Files the rule cannot change without moving pinned bytes, each run only in a
# leased process. Every entry's pin is checked by PinnedTests, so the list
# cannot become a place to park an unleased script.
PINNED = {
    # A design input of registered DE25 cores (editing it moves their
    # BUILD_ID). It hands quartus_sta to a helper, in its producer's process,
    # which imported quartus_tools and holds the lease from locate_quartus.
    "sources/misteross/boards/de25nano/scanout/audio_reference.py": "registered",
    # Names quartus_sh and the rest only to hash them; the only program it
    # starts is quartus_pfg, which takes no slot.
    "sources/misteross/prototypes/de25_board_control/seal.py": "hash-only",
    # Builds the installation's quartus_<name> paths only to run ldd on them
    # and record their libraries (execution identity); it never runs them.
    "sources/misteross/cores/fes-pc386/tools/pc386_execution.py": "hash-only",
}


SHELL_SEPARATORS = {";", "&&", "||", "|", "&", "(", ")", ";;", "|&", "{", "}", "!"}
NOT_RUNS = {"echo", "printf", "fail", "grep", "[", "test", "[["}
SUBSTITUTION = re.compile(r"(\$\(|`)")


def _shell_words(text: str) -> list[str]:
    """Words and separators as the shell splits them (quotes and # comments
    honoured; ;&|<>() split words)."""
    lexer = shlex.shlex(text, posix=True, punctuation_chars=True)
    lexer.whitespace_split = True
    try:
        return list(lexer)
    except ValueError:
        return text.split()


def shell_runs(text: str):
    """(line, reason) for each leased Quartus program a shell script runs
    outside `quartus_jobs.py run`.

    Lines are split into simple commands by a real shell tokenizer (quotes,
    comments and separators as the shell sees them). In a command, a word
    naming a leased program is a run unless it is a --version/--help probe,
    the operand of a test command, an argument of echo/printf/fail/grep, or
    after the `--` of a `quartus_jobs.py run`. A command substitution that
    names one is always a run, wherever it appears."""
    logical, start = "", 0
    for number, line in enumerate(text.splitlines(), 1):
        if not logical:
            start = number
        if line.endswith("\\"):
            logical += line[:-1] + " "
            continue
        logical += line
        current, logical = logical, ""
        words = _shell_words(current)
        commands, command = [], []
        for word in words:
            if word in SHELL_SEPARATORS:
                commands.append(command)
                command = []
            else:
                command.append(word)
        commands.append(command)
        for command in commands:
            head = next((w for w in command if "=" not in w.split("/")[0]), "")
            for index, word in enumerate(command):
                # A quoted payload (sh -c '...', bash -c, eval, ssh chip-30x0-ai-dev '...')
                # is shell code: scan it as such, unless it is only a message.
                # Any argument naming one is re-read as shell code, whitespace or
                # not (sh -c 'quartus_sh>log'); a word that does not split is
                # its own command there, so the recursion ends.
                if index > 0 and os.path.basename(head) not in NOT_RUNS and LEASED.search(word) \
                        and not SUBSTITUTION.search(word) and _shell_words(word) != [word]:
                    for _, why in shell_runs(word):
                        yield start, why
                    continue
                for inner in SUBSTITUTION.split(word)[1:]:
                    if LEASED.search(inner):
                        yield start, f"runs {LEASED.search(inner).group(0)} in a command substitution"
                # A leased program put in a variable (tool=quartus_sh) can run
                # under any name later: the assignment itself is refused.
                # Anywhere in the value: tool='quartus_sh --flow compile top'.
                assigned = re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=(.*)", word, re.S)
                if assigned and LEASED.search(assigned.group(2)):
                    yield start, f"assigns {LEASED.search(assigned.group(2)).group(0)} to a variable"
                    continue
                if SUBSTITUTION.search(word) or not LEASED.search(os.path.basename(word)) \
                        or not LEASED.fullmatch(os.path.basename(word)):
                    continue
                if index + 1 < len(command) and PROBE.match(command[index + 1]):
                    continue
                # printf -v NAME stores its output in a variable: an assignment.
                if os.path.basename(head) == "printf" and "-v" in command[:index]:
                    yield start, f"stores {os.path.basename(word)} in a variable with printf -v"
                    continue
                if os.path.basename(head) in NOT_RUNS and index > 0:
                    continue
                if "--" in command[:index] and any(w.endswith("quartus_jobs.py") for w in command[:index]) \
                        and "run" in command[:command.index("--")]:
                    continue
                yield start, f"runs {os.path.basename(word)} outside quartus_jobs.py run"


LEASED_NAMES = qt.LEASED_PROGRAMS


def _names_a_program_prefix(value: str) -> bool:
    """A string ending in a proper prefix of a leased program's name
    ('quartus_', '.../quartus_f'), which code can complete at run time."""
    match = re.search(r"(?:^|[/\s])quartus_([a-z]*)$", value)
    return bool(match) and any(name.startswith(match.group(1)) and name != match.group(1) for name in LEASED_NAMES)


LAUNCH_NAMES = {"run", "Popen", "call", "check_call", "check_output", "system", "popen", "spawnl", "spawnv",
                "spawnlp", "spawnvp", "spawnve", "spawnvpe", "execv", "execvp", "execve", "execl", "execlp",
                "execvpe", "posix_spawn", "posix_spawnp"}


def _is_launch_call(node: ast.AST) -> bool:
    if not isinstance(node, ast.Call):
        return False
    name = node.func.attr if isinstance(node.func, ast.Attribute) else getattr(node.func, "id", "")
    return name in LAUNCH_NAMES


def _module_names(tree: ast.Module) -> set[str]:
    """Names bound in module scope (not inside a function): functions,
    classes and assignments of any form, wherever in the module's own
    statements, conditional blocks included."""
    names, pending = set(), list(tree.body)
    while pending:
        node = pending.pop()
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            names.add(node.name)
            if isinstance(node, ast.ClassDef):
                pending.extend(node.body)
            continue
        if isinstance(node, ast.Lambda):
            continue
        if isinstance(node, (ast.Assign, ast.AnnAssign, ast.AugAssign, ast.NamedExpr)):
            targets = node.targets if isinstance(node, ast.Assign) else [node.target]
            for target in targets:
                names.update(n.id for n in ast.walk(target) if isinstance(n, ast.Name))
        pending.extend(ast.iter_child_nodes(node))
    return names


def _root_name(node: ast.AST) -> str | None:
    """The name an attribute or subscript chain starts from (a.b[c].d -> a)."""
    while isinstance(node, (ast.Attribute, ast.Subscript, ast.Call)):
        node = node.func if isinstance(node, ast.Call) else node.value
    return node.id if isinstance(node, ast.Name) else None


def _calls_local(node: ast.AST, local: set[str]) -> bool:
    """A call of a module-bound name (f(), or a lambda bound to one), which
    may run any of the module's code. Method calls on module objects
    (SPEC.loader.exec_module(), ROOT.resolve()) are ordinary module setup and
    are not counted; a decorator is (see _applies_local_decorator)."""
    return isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id in local


def _applies_local_decorator(node: ast.AST, local: set[str]) -> bool:
    """A def or class with a decorator starting from a module-bound name
    (@launch, @decorators.launch): defining it calls that decorator."""
    decorators = getattr(node, "decorator_list", ())
    return isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)) and any(
        _root_name(d) in local for d in decorators)


def _first_module_launch(tree: ast.Module) -> int | None:
    """The line of the first statement run at import that may start a
    process: a launch call, or any call to a name the module binds itself
    (a function, class, lambda or any assignment, however annotated or
    nested), which may launch through any indirection. Conditional blocks
    count; function bodies do not run at import."""
    local = _module_names(tree)
    first, pending = None, list(tree.body)
    while pending:
        node = pending.pop()
        if _applies_local_decorator(node, local):
            first = node.lineno if first is None else min(first, node.lineno)
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda)):
            pending.extend(_definition_time(node))  # these run at definition
            continue
        if _is_launch_call(node) or _calls_local(node, local):
            first = node.lineno if first is None else min(first, node.lineno)
        pending.extend(ast.iter_child_nodes(node))
    return first


def _is_main_guard(node: ast.AST) -> bool:
    test = getattr(node, "test", None)
    return (isinstance(node, ast.If) and isinstance(test, ast.Compare) and isinstance(test.left, ast.Name)
            and test.left.id == "__name__" and len(test.comparators) == 1
            and len(test.ops) == 1 and isinstance(test.ops[0], ast.Eq)
            and isinstance(test.comparators[0], ast.Constant) and test.comparators[0].value == "__main__")


def _launches_only_from_entry(tree: ast.Module) -> bool:
    """No launch call anywhere at module level, and calls to the module's own
    names at module level only inside its `if __name__ == "__main__":` entry,
    which runs after every import above it."""
    local = _module_names(tree)
    pending = [(node, False) for node in tree.body]
    while pending:
        node, in_entry = pending.pop()
        if _applies_local_decorator(node, local) and not in_entry:
            return False
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda)):
            pending.extend((part, in_entry) for part in _definition_time(node))
            continue
        if _is_launch_call(node):
            return False
        if _calls_local(node, local) and not in_entry:
            return False
        if _is_main_guard(node):
            # Only the guard's body is the script entry; its else runs on import.
            pending.extend((child, True) for child in node.body)
            pending.extend((child, in_entry) for child in [node.test, *node.orelse])
            continue
        pending.extend((child, in_entry) for child in ast.iter_child_nodes(node))
    return True


def _imports_of_node(node: ast.AST, path: Path, roots: tuple[Path, ...]) -> set[Path]:
    """The in-repo modules one import statement brings in."""
    holder = ast.Module(body=[node], type_ignores=[])
    return _imports_tree(holder, path, roots)


def calls_locate_quartus(text: str) -> bool:
    """A real call to a locate_quartus (not a mention in a comment or
    docstring). The repository's wrappers all delegate to
    quartus_tools.locate_quartus (checked below), which takes the lease."""
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return False
    return any(isinstance(node, ast.Call) and (getattr(node.func, "attr", None) == "locate_quartus"
                                               or getattr(node.func, "id", None) == "locate_quartus")
               for node in ast.walk(tree))


def python_names_leased(text: str) -> bool:
    """A leased program name in the code: a string constant (after Python
    joins adjacent literals, "quartus_" "fit"), not a docstring or comment."""
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return bool(LEASED.search(text))
    docstrings = {id(body[0].value) for body in (getattr(node, "body", None) for node in ast.walk(tree))
                  if isinstance(body, list) and body and isinstance(body[0], ast.Expr)
                  and isinstance(body[0].value, ast.Constant)}
    # A part of a name built at run time ('quartus_' + 'fit', f'quartus_{x}')
    # counts as naming one.
    def text_of(node):
        if isinstance(node, ast.Constant) and isinstance(node.value, (str, bytes)) and id(node) not in docstrings:
            return node.value.decode("latin-1") if isinstance(node.value, bytes) else node.value
        return None

    return any((value := text_of(node)) is not None
               and (LEASED.search(value) or _names_a_program_prefix(value))
               for node in ast.walk(tree))


def python_launches(text: str) -> bool:
    """Whether a module can start a process, by its bindings, not spelling:
    any import of subprocess or asyncio's subprocess API, and any os
    exec/spawn/system/popen use, however aliased."""
    if LAUNCH.search(text):
        return True
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return True
    os_launch = re.compile(r"(exec|spawn|posix_spawn|system|popen|fork)")
    for node in ast.walk(tree):
        if isinstance(node, ast.Import) and any(a.name.split(".")[0] in ("subprocess", "pty") for a in node.names):
            return True
        if isinstance(node, ast.ImportFrom) and node.module:
            if node.module.split(".")[0] in ("subprocess", "pty") or node.module.startswith("asyncio"):
                return True
            if node.module == "os" and any(os_launch.match(a.name) for a in node.names):
                return True
        if isinstance(node, ast.Attribute) and os_launch.match(node.attr) and \
                isinstance(node.value, ast.Name):
            return True
        if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == "__import__":
            return True
    return False


def unleased_quartus(root: Path, files: list[str], misteross: Path | None = None) -> list[str]:
    """Each tracked script that could run a leased Quartus program unleased.

    A Python module that names a leased Quartus program in its code (it may
    launch it, or hand it to a helper that does) must import
    scripts.quartus_tools, before any module-level launch, directly or through
    the in-repo modules it imports or loads by path: that import installs the audit hook which
    refuses any licensed Quartus program without a lease, and locate_quartus
    takes the lease. A shell script may run a leased Quartus program only as a
    `--version` probe or under `quartus_jobs.py run`.

    Out of scope: tests (they run stand-in programs) and docs/validation/
    (frozen evidence of past runs, never rerun as tooling)."""
    misteross = misteross or root / "sources/misteross"
    roots = (misteross, root)
    tools = (misteross / "scripts/quartus_tools.py").resolve()
    failures = []

    def imports_a_locator(path: Path) -> bool:
        """Whether the module's certain imports bring in a module that defines
        a locate_quartus (each delegates to the leasing one, as checked
        below): a call to it then runs inside the leasing family."""
        for found in _imports(path, roots):
            try:
                tree = ast.parse(found.read_text(encoding="utf-8"))
            except (SyntaxError, UnicodeDecodeError, OSError):
                continue
            if found == tools or any(isinstance(n, ast.FunctionDef) and n.name == "locate_quartus"
                                     for n in tree.body):
                return True
        return False

    def leased(path: Path) -> bool:
        # In the module itself, the import must come before any launch at
        # module level, which would otherwise run before the hook exists.
        try:
            tree = ast.parse(path.read_text(encoding="utf-8"))
        except (SyntaxError, UnicodeDecodeError, OSError):
            tree = None
        if tree is not None:
            first_launch = _first_module_launch(tree)
            if first_launch is not None:
                direct = [node.lineno for node in _module_level(tree)
                          if isinstance(node, (ast.Import, ast.ImportFrom))
                          and any(reaches(found) for found in _imports_of_node(node, path, roots))]
                if not direct or min(direct) > first_launch:
                    return False
        return reaches(path.resolve())

    def reaches(path: Path) -> bool:
        pending, seen = [path.resolve()], set()
        while pending:
            current = pending.pop()
            if current == tools:
                return True
            if current in seen:
                continue
            seen.add(current)
            pending.extend(_imports(current, roots))
        return False

    for name in files:
        if name.startswith(("docs/validation/", "sources/misteross/docs/validation/")) or "/tests/" in f"/{name}":
            continue
        base = name.rsplit("/", 1)[-1]
        if base.startswith("test_") or base.endswith("_test.py") or name.endswith("scripts/quartus_tools.py"):
            continue
        path = root / name
        if not path.is_file() or path.is_symlink():
            continue
        try:
            text = path.read_text(encoding="utf-8")
        except (UnicodeDecodeError, OSError):
            continue
        first = text.split("\n", 1)[0]
        is_python = name.endswith(".py") or (first.startswith("#!") and "python" in first)
        is_shell = name.endswith((".sh", ".bash")) or (first.startswith("#!") and re.search(r"\b(ba|da|z)?sh\b", first))
        if is_python:
            if name in PINNED and root == REPO:
                continue
            # Naming a program is enough: it may be handed to a launching
            # helper in another module (helper.launch(['quartus_fit'])).
            # A module that defines a locate_quartus (delegating to the leasing
            # one, checked below) is part of the leasing family itself.
            # Either exemption holds only for a module whose launches go
            # through its functions from the script entry (`if __name__ ==
            # "__main__":`), never a launch at module level before the hook.
            parsed = ast.parse(text) if text else None
            entry_only = parsed is not None and _launches_only_from_entry(parsed)
            locator = entry_only and any(
                isinstance(n, ast.FunctionDef) and n.name == "locate_quartus" for n in parsed.body)
            if python_names_leased(text) and not locator \
                    and not (entry_only and calls_locate_quartus(text) and imports_a_locator(path)) \
                    and not leased(path):
                failures.append(f"{name}: names a Quartus program, but never imports scripts.quartus_tools")
        elif is_shell:
            # No raw-text prefilter: the shell joins quoted fragments
            # (quartus_""sh), so only its own tokenizer can tell.
            failures.extend(f"{name}:{number}: {why}" for number, why in shell_runs(text))
    return failures


class StaticRuleTests(unittest.TestCase):
    def test_every_quartus_invocation_in_the_repository_takes_the_lease(self):
        files = subprocess.check_output(["git", "-C", str(REPO), "ls-files"], text=True).split()
        self.assertEqual(unleased_quartus(REPO, files), [])

    def test_every_locate_quartus_delegates_to_the_leasing_one(self):
        # The rule accepts a call to any locate_quartus, so each definition
        # outside quartus_tools must call quartus_tools.locate_quartus.
        listed = subprocess.check_output(["git", "-C", str(REPO), "grep", "-l", "def locate_quartus", "--",
                                          ":!docs/validation"], text=True).split()
        self.assertIn("sources/misteross/scripts/quartus_tools.py", listed)
        for name in listed:
            if name.endswith("scripts/quartus_tools.py"):
                continue
            tree = ast.parse((REPO / name).read_text())
            for node in ast.walk(tree):
                if isinstance(node, ast.FunctionDef) and node.name == "locate_quartus":
                    calls = [n for n in ast.walk(node) if isinstance(n, ast.Call)
                             and isinstance(n.func, ast.Attribute) and n.func.attr == "locate_quartus"
                             and isinstance(n.func.value, ast.Name) and n.func.value.id == "quartus_tools"]
                    self.assertTrue(calls, f"{name}: locate_quartus does not call quartus_tools.locate_quartus")

    def scan(self, layout: dict[str, str]) -> list[str]:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "sources/misteross/scripts").mkdir(parents=True)
            (root / "sources/misteross/scripts/quartus_tools.py").write_text("")
            for name, text in layout.items():
                (root / name).parent.mkdir(parents=True, exist_ok=True)
                (root / name).write_text(textwrap.dedent(text))
            return unleased_quartus(root, list(layout))

    # The shape the repository actually uses: the command is a list built from
    # a located program and handed to a local run() helper.
    UNLEASED_MODULE = """
        import subprocess
        def run(command, cwd):
            return subprocess.run(command, cwd=cwd, check=True)
        def fit(tool, project):
            run([str(tool.with_name("quartus_fit")), project], project)
        """

    def test_counterexample_an_unleased_fit_helper_is_caught(self):
        failures = self.scan({"sources/misteross/boards/x/build.py": self.UNLEASED_MODULE})
        self.assertEqual(len(failures), 1)
        self.assertIn("boards/x/build.py", failures[0])

    def test_counterexample_own_discovery_without_locate_quartus_is_caught(self):
        failures = self.scan({"sources/misteross/scripts/probe.py": """
            import os, subprocess
            def compile_project(project):
                root = os.environ["QUARTUS_ROOTDIR"]
                subprocess.run([root + "/bin/quartus_sh", "--flow", "compile", "top"], cwd=project)
            """})
        self.assertEqual(len(failures), 1)

    def test_a_module_that_imports_the_lease_passes(self):
        self.assertEqual(self.scan({"sources/misteross/boards/x/build.py":
                                    "from scripts.quartus_tools import locate_quartus\n"
                                    + textwrap.dedent(self.UNLEASED_MODULE)}), [])

    def test_a_receiver_loaded_through_a_leasing_module_passes(self):
        self.assertEqual(self.scan({
            "sources/misteross/boards/x/helper.py": "from scripts import quartus_tools\n",
            "sources/misteross/boards/x/build.py":
                "import importlib.util\nspec = importlib.util.spec_from_file_location('h', 'helper.py')\n"
                + textwrap.dedent(self.UNLEASED_MODULE)}), [])

    def test_counterexample_a_conditional_leasing_import_does_not_count(self):
        # Codex P1 at 502d9f161: an import under if False / TYPE_CHECKING
        # never installs the hook.
        for guard in ("if False:", "if TYPE_CHECKING:"):
            failures = self.scan({"sources/misteross/scripts/x.py":
                                  f"import subprocess\n{guard}\n    from scripts import quartus_tools\n"
                                  "subprocess.run(['quartus_fit', 'top'])\n"})
            self.assertEqual(len(failures), 1, guard)
        # Codex P1 at 3e1144c04: an except handler (or else) may never run.
        for handler in ("try:\n    pass\nexcept Exception:\n    from scripts import quartus_tools\n",
                        "try:\n    pass\nexcept Exception:\n    pass\nelse:\n    from scripts import quartus_tools\n"):
            failures = self.scan({"sources/misteross/scripts/y.py":
                                  "import subprocess\n" + handler + "subprocess.run(['quartus_fit', 'top'])\n"})
            self.assertEqual(len(failures), 1, handler)
        # Codex P1 at 1406e08bc: a try body may raise before the import.
        self.assertEqual(len(self.scan({"sources/misteross/scripts/z.py":
                                        "import subprocess\ntry:\n    raise RuntimeError()\n"
                                        "    from scripts import quartus_tools\nexcept RuntimeError:\n    pass\n"
                                        "subprocess.run(['quartus_fit', 'top'])\n"})), 1)
        self.assertEqual(self.scan({"sources/misteross/scripts/w.py":
                                    "import subprocess\ntry:\n    pass\nfinally:\n"
                                    "    from scripts import quartus_tools\nsubprocess.run(['quartus_fit', 'top'])\n"}), [])

    def test_counterexample_a_launch_before_the_leasing_import(self):
        # Codex P1 at 6b0f2a858: the first call runs before the hook exists.
        failures = self.scan({"sources/misteross/scripts/late.py":
                              "import subprocess\nsubprocess.run(['quartus_fit', 'top'])\n"
                              "from scripts import quartus_tools\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1 at 00058c57d: through a module function called first.
        failures = self.scan({"sources/misteross/scripts/late2.py":
                              "import subprocess\ndef launch():\n    subprocess.run(['quartus_fit', 'top'])\n"
                              "launch()\nfrom scripts import quartus_tools\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1 at d7afe97c7: a decorator reached through a module object.
        failures = self.scan({"sources/misteross/scripts/attrdeco.py":
                              "import subprocess, types\ndef launch(f):\n"
                              "    subprocess.run(['quartus_fit', 'top'])\n    return f\n"
                              "decorators = types.SimpleNamespace(launch=launch)\n"
                              "@decorators.launch\ndef g():\n    pass\nfrom scripts import quartus_tools\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1s at 58bd4df1c: a bare local decorator, and the main guard's else.
        failures = self.scan({
            "sources/misteross/scripts/deco.py":
                "import subprocess\ndef launch(f):\n    subprocess.run(['quartus_fit', 'top'])\n    return f\n"
                "@launch\ndef g():\n    pass\nfrom scripts import quartus_tools\n",
            "sources/misteross/scripts/elsemain.py":
                "import subprocess\ndef main():\n    subprocess.run(['quartus_fit', 'top'])\n"
                "def locate_quartus(root):\n    from scripts import quartus_tools\n"
                "    return quartus_tools.locate_quartus(root, None, None)\n"
                "if __name__ == '__main__':\n    pass\nelse:\n    main()\n"})
        self.assertEqual(sorted(f.split(":")[0] for f in failures),
                         ["sources/misteross/scripts/deco.py", "sources/misteross/scripts/elsemain.py"])
        # Codex P1 at b203f1221: an inverted main guard runs on import.
        failures = self.scan({"sources/misteross/scripts/notmain.py":
                              "import subprocess\ndef main():\n    subprocess.run(['quartus_fit', 'top'])\n"
                              "def locate_quartus(root):\n    from scripts import quartus_tools\n"
                              "    return quartus_tools.locate_quartus(root, None, None)\n"
                              "if __name__ != '__main__':\n    main()\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1 at 4dac8285a: a locator-defining module that launches first.
        failures = self.scan({"sources/misteross/scripts/locfirst.py":
                              "import subprocess\nsubprocess.run(['quartus_fit', 'top'])\n"
                              "from scripts import quartus_tools\n"
                              "def locate_quartus(root):\n    return quartus_tools.locate_quartus(root, None, None)\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1 at 212b78f76: a locate_quartus call with nothing imported
        # that provides it (if False: locate_quartus()).
        failures = self.scan({"sources/misteross/scripts/unreached.py":
                              "import subprocess\nif False:\n    locate_quartus()\n"
                              "subprocess.run(['quartus_fit', 'top'])\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1s at 7aa55d9fc: a launch in a default or decorator, an import
        # in a with body, and locate_quartus only in a docstring.
        failures = self.scan({
            "sources/misteross/scripts/dflt.py": "import subprocess\n"
                                                 "def f(x=subprocess.run(['quartus_fit', 'top'])):\n    pass\n"
                                                 "from scripts import quartus_tools\n",
            "sources/misteross/scripts/withs.py": "import subprocess\nfrom contextlib import suppress\n"
                                                  "with suppress(RuntimeError):\n    raise RuntimeError()\n"
                                                  "    from scripts import quartus_tools\n"
                                                  "subprocess.run(['quartus_fit', 'top'])\n",
            "sources/misteross/scripts/doc.py": '"""Uses locate_quartus() elsewhere."""\nimport subprocess\n'
                                                "subprocess.run(['quartus_fit', 'top'])\n"})
        self.assertEqual(sorted(f.split(":")[0] for f in failures),
                         ["sources/misteross/scripts/dflt.py", "sources/misteross/scripts/doc.py",
                          "sources/misteross/scripts/withs.py"])
        # Codex P1 at 71686c161: an annotated lambda binding.
        failures = self.scan({"sources/misteross/scripts/late5.py":
                              "import subprocess\nlaunch: object = lambda: subprocess.run(['quartus_fit', 'top'])\n"
                              "launch()\nfrom scripts import quartus_tools\n"})
        self.assertEqual(len(failures), 1)
        # Codex P1s at 4b6eaaa2a: a lambda launcher, and a byte-string name.
        failures = self.scan({"sources/misteross/scripts/late4.py":
                              "import subprocess\nlaunch = lambda: subprocess.run(['quartus_fit', 'top'])\n"
                              "launch()\nfrom scripts import quartus_tools\n",
                              "sources/misteross/scripts/bytes.py":
                              "import subprocess\nsubprocess.run([b'quartus_fit', b'top'])\n"})
        self.assertEqual(sorted(f.split(":")[0] for f in failures),
                         ["sources/misteross/scripts/bytes.py", "sources/misteross/scripts/late4.py"])
        # Codex P1 at c6cd0929e: a launcher defined under a conditional.
        failures = self.scan({"sources/misteross/scripts/late3.py":
                              "import subprocess\nif True:\n    def launch():\n"
                              "        subprocess.run(['quartus_fit', 'top'])\n    launch()\n"
                              "from scripts import quartus_tools\n"})
        self.assertEqual(len(failures), 1)
        self.assertEqual(self.scan({"sources/misteross/scripts/main.py":
                                    "import subprocess\nfrom scripts import quartus_tools\n"
                                    "def main():\n    subprocess.run(['quartus_fit', 'top'])\n"
                                    "if __name__ == '__main__':\n    main()\n"}), [])
        self.assertEqual(self.scan({"sources/misteross/scripts/early.py":
                                    "import subprocess\nfrom scripts import quartus_tools\n"
                                    "subprocess.run(['quartus_fit', 'top'])\n"}), [])

    def test_counterexample_a_launch_delegated_to_a_helper_module(self):
        # Codex P1 at 9c647e213: helper.py launches, the producer names.
        failures = self.scan({
            "sources/misteross/scripts/helper.py": "import subprocess\ndef launch(argv):\n    subprocess.run(argv)\n",
            "sources/misteross/scripts/producer.py": "from scripts import helper\nhelper.launch(['quartus_fit', 'top'])\n"})
        self.assertEqual([f.split(":")[0] for f in failures], ["sources/misteross/scripts/producer.py"])

    def test_counterexample_naming_a_leasing_module_in_a_string_is_not_loading_it(self):
        failures = self.scan({
            "sources/misteross/boards/x/helper.py": "from scripts import quartus_tools\n",
            "sources/misteross/boards/x/build.py":
                "INPUTS = ('helper.py', 'scripts/quartus_tools.py')\n" + textwrap.dedent(self.UNLEASED_MODULE)})
        self.assertEqual(len(failures), 1)

    def test_counterexample_aliased_launches_and_split_names_are_caught(self):
        # Codex P1s at 7bfc1b435: import subprocess as s; s.run(...), a
        # directly imported run, and "quartus_" "fit" joined by Python.
        failures = self.scan({
            "sources/misteross/scripts/a.py": "import subprocess as s\ns.run(['quartus_fit', 'top'])\n",
            "sources/misteross/scripts/b.py": "from subprocess import run as go\ngo(['quartus_fit', 'top'])\n",
            "sources/misteross/scripts/c.py": "import subprocess as s\ns.run(['quartus_' 'fit', 'top'])\n",
            "sources/misteross/scripts/f.py": "import subprocess\nsubprocess.run(['quartus_' + 'fit', 'top'])\n",
            "scripts/d.sh": "#!/bin/sh\nquartus_\"\"sh --flow compile top\n",
            "scripts/e": "#!/bin/bash\nquartus_sh --flow compile top\n",
        })
        self.assertEqual(sorted(f.split(":")[0] for f in failures),
                         ["scripts/d.sh", "scripts/e", "sources/misteross/scripts/a.py",
                          "sources/misteross/scripts/b.py", "sources/misteross/scripts/c.py",
                          "sources/misteross/scripts/f.py"])

    def test_the_static_and_runtime_program_sets_are_one(self):
        # Codex P1 at d0280a029: quartus_sim/jli/staw were leased at run
        # time but not scanned.
        for name in qt.LEASED_PROGRAMS:
            self.assertTrue(LEASED.search(f"quartus_{name}"), name)
            self.assertTrue(qt.QUARTUS_PROGRAM.fullmatch(f"quartus_{name}"), name)
        self.assertEqual(len(self.scan({"sources/misteross/scripts/sim.py":
                                        "import subprocess\nsubprocess.run(['quartus_sim'])\n"})), 1)

    def test_a_cpf_conversion_alone_is_not_a_leased_program(self):
        self.assertEqual(self.scan({"sources/misteross/scripts/convert.py": """
            import subprocess
            subprocess.run(["quartus_cpf", "-c", "a.sof", "a.rbf"])
            """}), [])

    def test_counterexample_a_shell_compile_is_caught_and_a_version_probe_is_not(self):
        failures = self.scan({"scripts/job.sh": """
            #!/bin/bash
            "$QUARTUS_ROOTDIR/bin/quartus_sh" --version > version.txt
            "$QUARTUS_ROOTDIR/bin/quartus_sh" --flow compile top
            python3 scripts/quartus_jobs.py run --edition pro -- quartus_sh --flow compile top
            [ -x "$Q/quartus_sh" ] || fail "quartus_sh missing"
            [ -x $Q/quartus_sh ] && $Q/quartus_sh --flow compile top
            test -f /opt/latest/quartus_fit && /opt/latest/quartus_fit top
            echo "running quartus_sh now"; quartus_sh --flow compile top
            echo "$(quartus_sh --flow compile top)"
            grep "`quartus_fit top`" file
            [ -x "$(quartus_sh --flow compile top)" ]
            echo "#"; quartus_sh --flow compile top
            echo "quartus_jobs.py run"; quartus_sh --flow compile top
            timeout 600 \\
              quartus_sh --flow compile top  # a continued line
            # quartus_sh --flow compile top   (a comment)
            sh -c 'quartus_sh --flow compile top'
            eval "quartus_fit top"
            ssh chip 'cd /data/x && quartus_sh --flow compile top'
            bash -c 'quartus_sh --version'
            sh -c 'quartus_sh>/tmp/log'
            sh -c 'quartus_sh&'
            eval 'quartus_fit>/tmp/x'
            tool=quartus_sh
            export Q=$ROOT/bin/quartus_fit
            tool='quartus_sh --flow compile top'; $tool
            cmd+=("$Q/quartus_sta" -t gate.tcl)
            printf -v tool %s quartus_sh; "$tool" --flow compile top
            """})
        self.assertEqual([f.split(": ")[0] for f in failures],
                         ["scripts/job.sh:4", "scripts/job.sh:7", "scripts/job.sh:8", "scripts/job.sh:9",
                          "scripts/job.sh:10", "scripts/job.sh:11", "scripts/job.sh:12", "scripts/job.sh:13",
                          "scripts/job.sh:14", "scripts/job.sh:15", "scripts/job.sh:18", "scripts/job.sh:19",
                          "scripts/job.sh:20", "scripts/job.sh:22", "scripts/job.sh:23", "scripts/job.sh:24",
                          "scripts/job.sh:25", "scripts/job.sh:26", "scripts/job.sh:27", "scripts/job.sh:28",
                          "scripts/job.sh:29"])


def registered_closure() -> set[Path]:
    """Every file a registered producer imports or loads by path, at any depth
    and from inside functions too (what its source closure can reach)."""
    recipes = tomllib.loads((REPO / "config/core-recipes.toml").read_text())
    producers = set()

    def collect(value):
        if isinstance(value, dict):
            for key, item in value.items():
                if key == "producer_script" and isinstance(item, str):
                    producers.add((MISTEROSS / item).resolve())
                collect(item)
        elif isinstance(value, list):
            for item in value:
                collect(item)

    collect(recipes)
    roots = (MISTEROSS, REPO)
    seen, pending = set(), [p for p in producers if p.is_file()]
    while pending:
        current = pending.pop()
        if current in seen:
            continue
        seen.add(current)
        tree = ast.parse(current.read_text(encoding="utf-8"))
        for node in ast.walk(tree):
            if isinstance(node, ast.Constant) and isinstance(node.value, str) and node.value.endswith(".py") \
                    and "\n" not in node.value and len(node.value) < 200:
                for candidate in ([r / node.value for r in roots] if "/" in node.value
                                  else [current.parent / node.value, current.parent.parent / node.value]):
                    if candidate.is_file():
                        pending.append(candidate.resolve())
        with mock.patch(f"{__name__}._module_level", ast.walk):
            pending.extend(_imports(current, roots))
    return seen


class PinnedTests(unittest.TestCase):
    def test_each_pinned_entry_is_still_pinned_and_still_needs_the_entry(self):
        closure = registered_closure()
        files = subprocess.check_output(["git", "-C", str(REPO), "ls-files"], text=True).split()
        for name, pin in PINNED.items():
            path = REPO / name
            if pin == "registered":
                self.assertIn(path.resolve(), closure, f"{name} is no longer in a registered closure")
            elif pin == "link-proof":
                self.assertTrue(name.startswith("sources/misteross/boards/de25nano/link-proof/"), name)
                self.assertNotIn(path.resolve(), closure, f"{name} is now in a registered closure")
            else:
                for line in path.read_text().splitlines():
                    if LEASED.search(line):
                        self.assertNotRegex(line, r"subprocess|\brun\(|Popen|with_name\([\"']", name)
            # A stale entry: the file would pass without it.
            with mock.patch.dict(PINNED, clear=True):
                self.assertTrue([f for f in unleased_quartus(REPO, [name]) if f.startswith(name)],
                                f"{name} passes the rule now; delete its PINNED entry")
        self.assertTrue(set(PINNED) <= set(files))


# ---------------------------------------------------------------------------
# Runtime lease
# ---------------------------------------------------------------------------

def child(code: str, pools: dict, **kwargs) -> subprocess.CompletedProcess:
    """Run code in a fresh interpreter whose lease pools are pools."""
    prelude = (f"import sys; sys.path.insert(0, {str(MISTEROSS)!r})\n"
               "from scripts import quartus_tools as qt\n"
               f"qt.LEASE_POOLS = {{}}; qt.DEFAULT_POOL = {pools!r}\n")
    return subprocess.run([sys.executable, "-c", prelude + textwrap.dedent(code)],
                          capture_output=True, text=True, timeout=60, **kwargs)


class LeaseTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        root = Path(self.directory.name)
        self.pools = {"pro": (str(root / "pro-1.lock"), str(root / "legacy-pro.lock")),
                      "lite": (str(root / "lite-1.lock"),)}
        patches = [mock.patch.object(qt, "LEASE_POOLS", {}), mock.patch.object(qt, "DEFAULT_POOL", self.pools),
                   mock.patch.dict(qt._process_held, clear=True)]
        for patch in patches:
            patch.start()
            self.addCleanup(patch.stop)

    def unrelated(self, code: str) -> Path:
        """Start code in a process that is not this one's descendant (setsid -f
        reparents it), as another owner's job would be. Returns its output."""
        output = Path(self.directory.name) / f"unrelated-{time.monotonic_ns()}.out"
        prelude = (f"import sys; sys.path.insert(0, {str(MISTEROSS)!r})\n"
                   "from scripts import quartus_tools as qt\n"
                   f"qt.LEASE_POOLS = {{}}; qt.DEFAULT_POOL = {self.pools!r}\n")
        script = Path(self.directory.name) / f"{output.stem}.py"
        script.write_text(prelude + textwrap.dedent(code))
        subprocess.run(["setsid", "-f", "sh", "-c", f'exec {shlex.quote(sys.executable)} '
                        f'{shlex.quote(str(script))} > {shlex.quote(str(output))} 2>&1'], check=True)
        return output

    def wait_for(self, output: Path, text: str, seconds: float = 20) -> str:
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if output.is_file() and text in output.read_text():
                return output.read_text()
            time.sleep(0.05)
        self.fail(f"{text!r} not in {output.read_text() if output.is_file() else 'no output'}")

    def test_slots_are_taken_in_order_reentrantly_and_released(self):
        with qt.quartus_lease("pro") as first:
            self.assertEqual(first, self.pools["pro"][0])
            with qt.quartus_lease("pro") as again:
                self.assertEqual(again, first)
            other = self.unrelated("with qt.quartus_lease('pro') as path: print('took', path, flush=True)\n")
            self.assertIn(f"took {self.pools['pro'][1]}", self.wait_for(other, "took"))
            self.assertEqual(qt.held_quartus_lease("pro"), first)
        self.assertIsNone(qt.held_quartus_lease("pro"))
        self.assertEqual(qt.flock_holders(self.pools["pro"][0]), set())

    def test_a_full_pool_waits_and_slot_files_are_never_replaced(self):
        with qt.quartus_lease("lite"):
            inode = os.stat(self.pools["lite"][0]).st_ino
            waiter = self.unrelated("print('waiting', flush=True)\n"
                                    "with qt.quartus_lease('lite'): print('took', flush=True)\n")
            self.wait_for(waiter, "waiting")
            time.sleep(3)
            self.assertNotIn("took", waiter.read_text())
        self.wait_for(waiter, "took")
        self.assertEqual(os.stat(self.pools["lite"][0]).st_ino, inode)

    def test_a_child_of_a_leasing_process_holds_the_lease(self):
        with qt.quartus_lease("pro") as path:
            result = child("print(qt.held_quartus_lease('pro'))", self.pools)
        self.assertEqual(result.stdout.strip(), path, result.stderr)

    def test_flock1_around_a_job_is_its_lease_and_never_deadlocks(self):
        # Lander's seal-remote.sh shape: flock <legacy> bash <job> runs a
        # producer, which locates Quartus and must not wait on its own parent.
        legacy = self.pools["pro"][1]
        code = ("import sys; sys.path.insert(0, %r)\n"
                "from scripts import quartus_tools as qt\n"
                "qt.LEASE_POOLS = {}; qt.DEFAULT_POOL = {'pro': (%r,), 'lite': ()}\n"
                "with qt.quartus_lease('pro') as path: print(path)\n") % (str(MISTEROSS), legacy)
        result = subprocess.run(["flock", legacy, "bash", "-c", shlex.join([sys.executable, "-c", code])],
                                capture_output=True, text=True, timeout=30)
        self.assertEqual(result.stdout.strip(), legacy, result.stderr)
        # Also when the descriptor did not survive (a close_fds launch): the
        # flock(1) process is still an ancestor holding the inode.
        closing = ("import subprocess, sys; raise SystemExit(subprocess.run([sys.executable, '-c', %r],"
                   " close_fds=True).returncode)") % code
        result = subprocess.run(["flock", "-o", legacy, sys.executable, "-c", closing],
                                capture_output=True, text=True, timeout=30)
        self.assertEqual(result.stdout.strip(), legacy, result.stderr)

    def test_parallel_seeds_under_an_ancestor_lease_each_count(self):
        # Codex P1 at 9b3488e06: under flock(1) or a `run` wrapper, every seed
        # thread reused the ancestor's one slot. The first claims it; the
        # second takes its own.
        legacy = self.pools["pro"][1]
        code = textwrap.dedent(f"""
            import sys, threading; sys.path.insert(0, {str(MISTEROSS)!r})
            from scripts import quartus_tools as qt
            qt.LEASE_POOLS = {{}}; qt.DEFAULT_POOL = {self.pools!r}
            took, both = [], threading.Barrier(2)
            def seed():
                with qt.quartus_lease('pro') as path:
                    took.append(path)
                    both.wait(10)
            threads = [threading.Thread(target=seed) for _ in range(2)]
            [t.start() for t in threads]; [t.join() for t in threads]
            print(sorted(took))
            """)
        result = subprocess.run(["flock", legacy, sys.executable, "-c", code],
                                capture_output=True, text=True, timeout=60)
        self.assertEqual(result.stdout.strip(), str(sorted(self.pools["pro"])), result.stderr)

    def test_seeds_under_a_one_slot_ancestor_take_turns(self):
        # Codex P1 at 3af7e3562: chip's Pro pool is the one legacy slot. Under
        # a wrapper holding it, the second seed waited on the physical lock
        # forever. It now waits for the first seed's claim instead.
        legacy = self.pools["pro"][1]
        code = textwrap.dedent(f"""
            import sys, threading, time; sys.path.insert(0, {str(MISTEROSS)!r})
            from scripts import quartus_tools as qt
            qt.LEASE_POOLS = {{}}; qt.DEFAULT_POOL = {{'pro': ({legacy!r},), 'lite': ()}}
            took = []
            def seed():
                with qt.quartus_lease('pro') as path:
                    took.append(path)
                    time.sleep(0.5)
            threads = [threading.Thread(target=seed) for _ in range(2)]
            [t.start() for t in threads]; [t.join() for t in threads]
            print(len(took), sorted(set(took)))
            """)
        result = subprocess.run(["flock", legacy, sys.executable, "-c", code],
                                capture_output=True, text=True, timeout=30)
        self.assertEqual(result.stdout.strip(), f"2 [{legacy!r}]", result.stderr)

    def test_parallel_threads_each_hold_their_own_slot(self):
        import threading
        took, release = [], threading.Event()

        def seed():
            with qt.quartus_lease("pro") as path:
                took.append(path)
                release.wait(10)

        threads = [threading.Thread(target=seed) for _ in range(2)]
        for thread in threads:
            thread.start()
        deadline = time.monotonic() + 10
        while len(took) < 2 and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertEqual(sorted(took), sorted(self.pools["pro"]))
        # The main thread took no lease of its own.
        self.assertIsNone(qt.held_quartus_lease("pro"))
        release.set()
        for thread in threads:
            thread.join()

    def test_a_thread_never_mistakes_another_threads_descriptor_for_an_inherited_slot(self):
        # Codex P1: while one thread opens (or closes) its slot descriptors,
        # another thread's inherited-descriptor scan must not flock them.
        import threading
        pool = (self.pools["lite"][0],)
        stop, wrongly = threading.Event(), []

        def churn():
            while not stop.is_set():
                with qt.quartus_lease("lite"):
                    pass

        def scan():
            while not stop.is_set():
                if qt._inherited_slot(pool) is not None:
                    wrongly.append(1)

        threads = [threading.Thread(target=churn), threading.Thread(target=scan)]
        for thread in threads:
            thread.start()
        time.sleep(2)
        stop.set()
        for thread in threads:
            thread.join()
        self.assertEqual(wrongly, [])

    def test_an_unrelated_holder_is_not_this_process_lease(self):
        holder = subprocess.Popen(["flock", self.pools["lite"][0], "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(self.pools["lite"][0]) and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertTrue(qt.flock_holders(self.pools["lite"][0]))
        self.assertIsNone(qt.held_quartus_lease("lite"))


class LaunchGuardTests(unittest.TestCase):
    """The audit hook, against a stand-in installation registered as licensed."""

    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        root = Path(self.directory.name)
        self.bin = root / "quartus" / "bin"
        self.bin.mkdir(parents=True)
        for name in ("quartus_sh", "quartus_fit", "quartus_sta", "quartus_cpf"):
            program = self.bin / name
            program.write_text(f"#!/bin/sh\necho {name} \"$@\"\n")
            program.chmod(0o755)
        digest = hashlib.sha256((self.bin / "quartus_sh").read_bytes()).hexdigest()
        pools = {"pro": (str(root / "pro.lock"),), "lite": (str(root / "lite.lock"),)}
        for patch in (mock.patch.dict(qt.LICENSED_QUARTUS_SH, {digest: "lite"}),
                      mock.patch.object(qt, "LEASE_POOLS", {}), mock.patch.object(qt, "DEFAULT_POOL", pools),
                      mock.patch.dict(qt._process_held, clear=True), mock.patch.dict(qt._licensed_dirs, clear=True)):
            patch.start()
            self.addCleanup(patch.stop)

    def test_counterexample_an_unleased_licensed_fit_is_refused(self):
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run([str(self.bin / "quartus_fit"), "top"], capture_output=True)

    def test_wrappers_and_shell_strings_are_seen_through(self):
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["/bin/sh", "run_logged.sh", "log", str(self.bin / "quartus_sh"), "--flow", "compile"])
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(f"{self.bin}/quartus_sta -t gate.tcl", shell=True)
        with self.assertRaises(qt.QuartusLeaseError):
            os.system(f"{self.bin}/quartus_sta -t gate.tcl")
        # Codex P1 at 9d516bdbf: the program only in the child's environment.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "$Q --flow compile top"], env=dict(os.environ, Q=str(self.bin / "quartus_sh")))
        # Codex P1 at 61760d878: the program only in the inherited environment.
        with mock.patch.dict(os.environ, {"Q": str(self.bin / "quartus_sh")}):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", "$Q --flow compile top"])
            with self.assertRaises(qt.QuartusLeaseError):
                os.system("$Q --flow compile top")
        # Codex P1 at c39608e8c: a --help in another environment value.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "$Q --flow compile top"],
                           env={"Q": str(self.bin / "quartus_sh"), "X": "--help", "PATH": "/usr/bin:/bin"})
        # ...a relative path resolved against the child's cwd...
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["./quartus_fit", "top"], cwd=str(self.bin))
        # Codex P1 at 79cc0a4ac: a relative PATH component, resolved from the
        # child's cwd, and a non-executable earlier match execvp skips.
        relative = Path(self.directory.name)
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["quartus_fit", "top"], cwd=str(relative), env={"PATH": "quartus/bin"})
        decoy = relative / "decoy"
        decoy.mkdir()
        (decoy / "quartus_fit").write_text("not a program\n")
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["quartus_fit", "top"], env={"PATH": f"{decoy}:{self.bin}"})
        # Codex P1s at 77920ff7d, 73a1bfe62 and 60968319c: which PATH entry
        # execvp ends up running depends on the failures it skips, so every
        # licensed executable on the child's PATH needs its lease, even
        # behind a runnable stand-in.
        standin = relative / "standin"
        standin.mkdir()
        (standin / "quartus_fit").write_text("#!/bin/sh\nexit 0\n")
        (standin / "quartus_fit").chmod(0o755)
        self.assertEqual(qt.licensed_quartus_editions(["quartus_fit", "top"], f"{standin}:{self.bin}"), {"lite"})
        self.assertEqual(qt.licensed_quartus_editions(["quartus_fit", "top"], str(standin)), set())
        self.assertEqual(qt.licensed_quartus_editions(["quartus_fit", "top"], f"{decoy}:{self.bin}"), {"lite"})
        # An executable stand-in whose interpreter is missing (ENOENT, and
        # execvp moves on to the licensed one).
        broken = relative / "broken"
        broken.mkdir()
        (broken / "quartus_fit").write_text("#!/definitely/missing/interpreter\n")
        (broken / "quartus_fit").chmod(0o755)
        self.assertEqual(qt.licensed_quartus_editions(["quartus_fit", "top"], f"{broken}:{self.bin}"), {"lite"})
        # ...and a bare name found on the child's PATH, not this process's.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["quartus_fit", "top"], env={"PATH": str(self.bin)})
        # Codex P1s at 7b395e311: the executed program given apart from argv,
        # a symlink to a licensed program, and a --help in another argument.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["alias", "--flow", "compile", "top"], executable=str(self.bin / "quartus_sh"))
        link_dir = Path(self.directory.name) / "links"
        link_dir.mkdir()
        (link_dir / "quartus_fit").symlink_to(self.bin / "quartus_fit")
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run([str(link_dir / "quartus_fit"), "top"])
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "$0 --flow compile top", str(self.bin / "quartus_sh"), "--help"])
        # Codex P1 at 1406e08bc: a command name assembled from expansions.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "Q=quartus_; Q=${Q}sh; $Q --flow compile top"], env={"PATH": str(self.bin)})
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "eval \"$CMD\""], env={"CMD": "true"})
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "timeout 60 $Q top"], env={"Q": "true"})
        # Codex P1s at dde501752: a brace expansion, and a remote command.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["bash", "-c", f"{self.bin}/quartus_{{fit,fit}} top"])
        for argv in (["ssh", "chip-30x0-ai-dev", "/licensed/bin/quartus_fit", "top"],
                     ["ssh", "-o", "BatchMode=yes", "chip-30x0-ai-dev", "cd /x && quartus_sh --flow compile top"]):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(argv)
        qt._check_remote_quartus(["ssh", "chip-30x0-ai-dev", "cd /x && python3 scripts/quartus_jobs.py run --edition pro -- "
                                  "quartus_sh --flow compile top"])
        qt._check_remote_quartus(["ssh", "chip-30x0-ai-dev", "bash -s"])
        # Codex P1s at cebe54754: the wrapper words in another command, and a
        # newline separating commands in shell code.
        with self.assertRaises(qt.QuartusLeaseError):
            qt._check_remote_quartus(["ssh", "chip-30x0-ai-dev", "echo", "quartus_jobs.py", "run", ";", "quartus_fit", "top"])
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", f"echo prelude\n{self.bin}/quartus_[f]it top"])
        # Codex P1s at dc41b52b6: a line continuation inside the name, and an
        # expansion in an ssh remote command word.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", f"{self.bin}/quartus_\\\nfit top"])
        with self.assertRaises(qt.QuartusLeaseError):
            qt._check_remote_quartus(["ssh", "chip-30x0-ai-dev", "/licensed/bin/quartus_[f]it", "top"])
        qt._check_remote_quartus(["ssh", "chip-30x0-ai-dev", "cat", "$HOME/x"])
        # Codex P1 at 212b78f76: ssh inside shell code.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "ssh chip-30x0-ai-dev /remote/bin/quartus_fit top"])
        # Codex P1 at ba4ada5d8: after a reserved word.
        # Codex P1s at ba4ada5d8 and bc73bffd1: after a reserved word, an
        # assignment or a redirection.
        for payload in ("if true; then ssh chip-30x0-ai-dev /remote/bin/quartus_fit top; fi",
                        "X=1 ssh chip-30x0-ai-dev /remote/bin/quartus_fit top", ">log ssh chip-30x0-ai-dev /remote/bin/quartus_fit top"):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", payload])
        # Codex P1 at d1a27455a: holding both local leases (so only the ssh
        # rule decides), an ssh that is env -u's operand must not hide the
        # ssh that runs.
        with qt.quartus_lease("lite"), qt.quartus_lease("pro"):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", "env -u ssh ssh chip-30x0-ai-dev /remote/bin/quartus_[f]it top"])
        # Codex P1 at 5f9fe167a: a program fed on stdin, which the hook cannot
        # read, locally or over ssh; quartus_jobs marks its own.
        for argv in (["ssh", "chip-30x0-ai-dev"], ["ssh", "chip-30x0-ai-dev", "sh -s"], ["sh"], ["bash", "-s"], ["python3", "-"],
                     # Codex P1s at bd91c3eca: behind a wrapper, and an option operand.
                     ["env", "python3", "-"], ["timeout", "60", "sh"], ["python3", "-W", "ignore"],
                     ["bash", "-o", "pipefail"],
                     # Codex P1s at 3c574e500: wrapped over ssh, and perl -c.
                     ["ssh", "chip-30x0-ai-dev", "env", "python3", "-"],
                     # Codex P1s at aa9250581: python -i, and clustered ssh options.
                     ["python3", "-i", "-c", "pass"], ["ssh", "-vp", "22", "chip-30x0-ai-dev", "python3", "-"],
                     # Codex P1 at d0280a029: a BusyBox applet.
                     ["busybox", "sh"],
                     # Codex P1 at 7d7659973: a BusyBox execution applet.
                     ["busybox", "env", "python3", "-"], ["busybox", "ssh", "chip-30x0-ai-dev"],
                     # Codex P1 at e1715f5f3: a stdin reader inside shell code.
                     ["sh", "-c", "python3 -"], ["sh", "-c", "X=1 bash -s"], ["sh", "-c", "cat x | python3"],
                     # Codex P1 at b134a0744: time's own option.
                     ["bash", "-c", "time -p python3 -"]):
            with self.assertRaises(qt.QuartusLeaseError, msg=argv):
                subprocess.run(argv, input="true\n", text=True, capture_output=True)
        with qt.stdin_program():
            self.assertEqual(subprocess.run(["sh"], input="true\n", text=True).returncode, 0)
        self.assertEqual(subprocess.run(["sh", "-c", "true"]).returncode, 0)
        self.assertEqual(subprocess.run(["sh", "-c", "echo python3 -; true"], capture_output=True).returncode, 0)
        self.assertEqual(subprocess.run(["python3", "-c", "pass"]).returncode, 0)
        # An argument that happens to read "unknown" is just an argument.
        self.assertEqual(qt.licensed_quartus_editions(["python3", "x.py", "unknown"]), set())
        self.assertEqual(subprocess.run(["python3", "-W", "ignore", "-c", "pass"]).returncode, 0)
        # Codex P2 at f1c5377c1: -Wignore is -W's attached operand, not -i.
        self.assertFalse(qt._reads_program_from_stdin(["python3", "-Wignore", "script.py"]))
        self.assertFalse(qt._reads_program_from_stdin(["python3", "-u", "-c", "pass"]))
        self.assertTrue(qt._reads_program_from_stdin(["python3", "-ic", "pass"]))
        self.assertTrue(qt._reads_program_from_stdin(["python3", "-W", "ignore"]))
        self.assertFalse(qt._reads_program_from_stdin(["python3", "-m", "pytest"]))
        # Codex P2 at 45fc393e0: informational options print and exit.
        for argv in (["python3", "--version"], ["python3", "-V"], ["python3", "--help"], ["python3", "-h"],
                     ["bash", "--version"]):
            self.assertFalse(qt._reads_program_from_stdin(argv), argv)
        self.assertEqual(subprocess.run(["python3", "--version"], capture_output=True).returncode, 0)
        # Codex P1 at 00058c57d: ssh behind an execution wrapper.
        for argv in (["env", "ssh", "chip-30x0-ai-dev", "/remote/bin/quartus_fit", "top"],
                     ["env", "-i", "X=1", "timeout", "60", "nice", "-n", "5", "ssh", "chip-30x0-ai-dev", "quartus_sh", "-t", "x"],
                     ["env", "-u", "X", "ssh", "chip-30x0-ai-dev", "/remote/bin/quartus_fit", "top"],
                     ["env", "-u", "ssh", "ssh", "chip-30x0-ai-dev", "/remote/bin/quartus_[f]it", "top"]):
            with self.assertRaises(qt.QuartusLeaseError):
                qt._check_remote_quartus(argv)
        # Codex P1 at 6b0f2a858: a command after a reserved word.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", f"if true; then {self.bin}/quartus_[f]it top; fi"])
        # Codex P1 at 4b6eaaa2a: a redirection before the command word.
        for payload in (f">log {self.bin}/quartus_[f]it top", f"2>&1 {self.bin}/quartus_[f]it top"):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", payload], cwd=self.directory.name)
        # Codex P1 at 941c04c72: a glob as the command word.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "./quartus_[f]it top"], cwd=str(self.bin))
        # Codex P1 at 35e36d0b5: an option operand of a wrapper.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "Q=quartus_; Q=${Q}sh; env -u X $Q --flow compile top"],
                           env={"PATH": str(self.bin)})
        self.assertEqual(subprocess.run(["sh", "-c", "echo $HOME; true"], capture_output=True).returncode, 0)
        # case patterns are not commands; a command inside a case arm still is.
        self.assertEqual(subprocess.run(["sh", "-c", 'case "$HOME" in *x*) true ;; *) true ;; esac'],
                                        capture_output=True).returncode, 0)
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "case x in x) $Q top ;; esac"], env={"Q": "true"})
        # POSIX [ and bash [[ test commands are not glob expansions; commands in
        # their branches are still checked.
        self.assertEqual(qt.licensed_quartus_editions(["bash", "-c", 'if [ -n "$HOME" ]; then true; fi']), set())
        self.assertEqual(subprocess.run(["sh", "-c", 'if [ -n "$HOME" ]; then true; fi'],
                                        capture_output=True).returncode, 0)
        self.assertEqual(subprocess.run(["bash", "-c", 'if [[ -n "$HOME" ]]; then true; fi'],
                                        capture_output=True).returncode, 0)
        for payload in ('if [ -n "$HOME" ]; then $Q top; fi',
                        f'if [ -n "$HOME" ]; then {self.bin}/quartus_[f]it top; fi'):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", payload], env={"Q": "true"})
        # Codex P1 at 3e1144c04: an assignment given to env as its own argument.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["env", f"Q={self.bin / 'quartus_sh'}", "sh", "-c", "$Q --flow compile top"])
        # Codex P1 at 7f7121f88: a shell-local assignment run later as $Q.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", "Q=quartus_sh; $Q --flow compile top"], env={"PATH": str(self.bin)})
        # Codex P1 at 827ccac13: a relative name in shell code is resolved
        # after its cd, which the hook cannot follow: some lease is needed.
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run(["sh", "-c", f"cd {self.bin}; ./quartus_fit top"])
        # Codex P1 at 502d9f161: it may resolve to either edition (PATH=/pro/bin;
        # quartus_sh), so one edition's lease is not enough; both are.
        with qt.quartus_lease("lite"):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", "PATH=/pro/bin; quartus_sh --flow compile top"])
            with qt.quartus_lease("pro"):
                self.assertEqual(subprocess.run(["sh", "-c", f"cd {self.bin}; ./quartus_fit top"],
                                                capture_output=True).returncode, 0)
        # Codex P1 at 34cd931cc: an operator attached to the program name.
        for payload in (f"{self.bin}/quartus_sh>/dev/null", f"{self.bin}/quartus_fit&", f"true;{self.bin}/quartus_fit"):
            with self.assertRaises(qt.QuartusLeaseError):
                subprocess.run(["sh", "-c", payload])

    def test_a_leased_fit_a_version_probe_and_a_conversion_run(self):
        self.assertEqual(subprocess.run([str(self.bin / "quartus_sh"), "--version"],
                                        capture_output=True).returncode, 0)
        self.assertEqual(subprocess.run([str(self.bin / "quartus_cpf"), "-c"], capture_output=True).returncode, 0)
        with qt.quartus_lease("lite"):
            self.assertEqual(subprocess.run([str(self.bin / "quartus_fit"), "top"],
                                            capture_output=True).returncode, 0)
        with self.assertRaises(qt.QuartusLeaseError):
            subprocess.run([str(self.bin / "quartus_fit"), "top"], capture_output=True)

    def test_a_stand_in_installation_is_never_leased(self):
        with mock.patch.dict(qt.LICENSED_QUARTUS_SH, clear=True), mock.patch.dict(qt._licensed_dirs, clear=True):
            self.assertEqual(subprocess.run([str(self.bin / "quartus_fit"), "top"],
                                            capture_output=True).returncode, 0)

    def test_locate_quartus_takes_no_slot_for_a_stand_in_that_authenticates(self):
        # A test fixture whose lock names its stand-in's digest (or that
        # patches the digest check) authenticates, but is not a licensed
        # installation: it must not take a build host's slot. Before the fix a
        # full test run held Powerboat's /tmp/fes-quartus-pro-1.lock for its
        # whole duration.
        repo = Path(self.directory.name)
        (self.bin / "quartus_sh").write_text(
            "#!/bin/sh\necho 'Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition'\n")
        digest = hashlib.sha256((self.bin / "quartus_sh").read_bytes()).hexdigest()
        lock = qt.QuartusLock("cores/x/quartus.lock", "lite",
                              "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition", "cyclonev", digest)
        with mock.patch.dict(qt.LICENSED_QUARTUS_SH, clear=True), mock.patch.dict(qt._licensed_dirs, clear=True):
            qt.locate_quartus(str(repo / "quartus"), repo, lock)
        self.assertIsNone(qt.held_quartus_lease("lite"))
        self.assertEqual(qt.flock_holders(qt.DEFAULT_POOL["lite"][0]), set())

    def test_locate_quartus_takes_the_lease_unless_one_is_held(self):
        repo = Path(self.directory.name)
        (self.bin / "quartus_sh").write_text(
            "#!/bin/sh\necho 'Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition'\n")
        digest = hashlib.sha256((self.bin / "quartus_sh").read_bytes()).hexdigest()
        qt.LICENSED_QUARTUS_SH[digest] = "lite"
        lock = qt.QuartusLock("cores/x/quartus.lock", "lite",
                              "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition", "cyclonev", digest)
        with qt.quartus_lease("lite") as path:
            qt.locate_quartus(str(repo / "quartus"), repo, lock)
            self.assertEqual(qt.held_quartus_lease("lite"), path)
        self.assertIsNone(qt.held_quartus_lease("lite"))
        qt.locate_quartus(str(repo / "quartus"), repo, lock)
        self.assertEqual(qt.held_quartus_lease("lite"), qt.DEFAULT_POOL["lite"][0])
        qt._process_held.pop("lite")[1].close()


def fake_dispatch(code: int) -> subprocess.Popen:
    """A finished dispatch with exit code code."""
    return subprocess.Popen(["sh", "-c", f"exit {code}"])


class JobsTests(unittest.TestCase):
    """scripts/quartus_jobs.py: the run wrapper, the picker and the remote program."""

    def setUp(self):
        from scripts import quartus_jobs
        self.jobs = quartus_jobs
        # The selection tests describe two local hosts, whatever the real list has.
        hosts = mock.patch.object(quartus_jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev"))
        hosts.start()
        self.addCleanup(hosts.stop)
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        root = Path(self.directory.name)
        # Don't let an agent's real host config change which mocked hosts the
        # jobs tests discover. This valid config names a different instance,
        # so fes-gcp-burst remains disabled unless a test explicitly enables
        # it through its existing mocks.
        burst_config = root / "gcp-burst.toml"
        burst_config.write_text(
            'project = "fes-test-project"\n'
            'zone = "europe-west3-a"\n'
            'instance = "fes-test-burst-disabled"\n'
            'key_file = "unused-test-key.json"\n',
            encoding="utf-8",
        )
        isolated_burst_config = mock.patch.dict(
            os.environ, {"FES_GCP_BURST_CONFIG": str(burst_config)}, clear=False,
        )
        isolated_burst_config.start()
        self.addCleanup(isolated_burst_config.stop)
        self.pools = {"pro": (str(root / "pro.lock"),), "lite": (str(root / "lite.lock"),)}
        # The temp directories live on /tmp, which a build host may keep under
        # the 30 GiB run refuses; the disk rule has its own test.
        plenty = shutil.disk_usage("/")._replace(free=500 * 1024 ** 3)
        self._place_dispatch_claim = quartus_jobs.place_dispatch_claim
        self._release_dispatch_claim = quartus_jobs.release_dispatch_claim
        for patch in (mock.patch.object(qt, "LEASE_POOLS", {}), mock.patch.object(qt, "DEFAULT_POOL", self.pools),
                      mock.patch.dict(qt._process_held, clear=True),
                      mock.patch.object(quartus_jobs, "active_burst_hosts", return_value=()),
                      mock.patch.object(quartus_jobs.shutil, "disk_usage", return_value=plenty),
                      mock.patch.object(quartus_jobs, "_mem_available_kib", return_value=500 * 1024 ** 2),
                      mock.patch.object(quartus_jobs, "ADMISSION_LOCK", str(root / "admission.lock")),
                      mock.patch.object(quartus_jobs, "ADMISSION_WAITERS", str(root / "waiting")),
                      mock.patch.object(quartus_jobs, "DISPATCH_CLAIMS", str(root / "claims")),
                      mock.patch.object(quartus_jobs, "place_dispatch_claim", return_value=None),
                      mock.patch.object(quartus_jobs, "release_dispatch_claim")):
            patch.start()
            self.addCleanup(patch.stop)
        self.jobs._VENDOR_BLOCK.clear()

    def test_pro_job_environment_caps_platform_designer_heap(self):
        with mock.patch.dict(os.environ, {"FES_QSYS_JAVA_XMX": "8g", "JAVA_TOOL_OPTIONS": "-Dfes.keep=1",
                                          "_JAVA_OPTIONS": ""}, clear=False):
            pro = self.jobs.job_environment("pro")
            lite = self.jobs.job_environment("lite")
        self.assertEqual(pro["JAVA_TOOL_OPTIONS"], "-Dfes.keep=1 -Xmx8g")
        self.assertEqual(pro["_JAVA_OPTIONS"], "-Xmx8g")
        self.assertNotIn("-Xmx", lite.get("JAVA_TOOL_OPTIONS", ""))
        with mock.patch.dict(os.environ, {"FES_QSYS_JAVA_XMX": "", "JAVA_TOOL_OPTIONS": "-Dfes.keep=1",
                                          "_JAVA_OPTIONS": ""}, clear=False):
            uncapped = self.jobs.job_environment("pro")
        self.assertEqual(uncapped["JAVA_TOOL_OPTIONS"], "-Dfes.keep=1")
        self.assertEqual(uncapped["_JAVA_OPTIONS"], "")

    def test_run_holds_the_lease_for_the_job_and_records_its_peak(self):
        run_dir = Path(self.directory.name) / "run"
        run_dir.mkdir()
        code = ("import sys; sys.path.insert(0, %r)\n"
                "from scripts import quartus_tools as qt\n"
                "qt.LEASE_POOLS = {}; qt.DEFAULT_POOL = %r\n"
                "block = bytearray(64 * 1024 * 1024)\n"
                "import time; time.sleep(1.5)\n"
                "raise SystemExit(0 if qt.held_quartus_lease('lite') else 3)\n") % (str(MISTEROSS), self.pools)
        with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            self.assertEqual(self.jobs.run("lite", "test", [sys.executable, "-c", code], sample_seconds=0.2), 0)
        record = json.loads((run_dir / "peak-rss.json").read_text())
        self.assertEqual(record["slot"], self.pools["lite"][0])
        self.assertGreater(record["peak_rss_kib"], 64 * 1024)
        receipt = json.loads((run_dir / "result.json").read_text())
        self.assertEqual(receipt["workload"]["class"], "full")
        self.assertEqual(receipt["reserved_peak_gib"], 6)
        self.assertIsNone(qt.held_quartus_lease("lite"))

    def test_remote_receipt_records_verified_identity_class_and_evidence(self):
        script, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", edition="pro",
            label="identity", command=["quartus_sh", "--version"],
            stamp="20261209T000000Z", origin="https://github.com/fes-system/fes.git")

        self.assertIn("identity-probe", script)
        self.assertIn('"reserved_peak_gib": 1', script)
        self.assertIn("quartus-pro-identity-v1", script)

    def test_remote_declared_peak_reaches_the_receipt_and_the_host_run(self):
        self.addCleanup(setattr, self.jobs, "DECLARED_PEAK_GIB", None)
        self.jobs.DECLARED_PEAK_GIB = 8
        script, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", edition="pro",
            label="syn", command=["quartus_syn", "core"],
            stamp="20261209T000000Z", origin="https://github.com/fes-system/fes.git")

        self.assertIn('"class": "declared"', script)
        self.assertIn('"reserved_peak_gib": 8', script)
        self.assertIn("--peak-gib 8 -- quartus_syn core", script)

    def test_remote_without_a_declared_peak_passes_none_on(self):
        script, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", edition="pro",
            label="syn", command=["quartus_syn", "core"],
            stamp="20261209T000000Z", origin="https://github.com/fes-system/fes.git")
        self.assertNotIn("--peak-gib", script)

    def test_the_host_probe_honours_every_holder_class(self):
        # pick charges a live holder as admission does: a declared holder its
        # declared peak, not the full peak.
        self.assertNotIn("__HOLDER_CLASSES__", self.jobs.PROBE)
        self.assertIn(repr(self.jobs.quartus_workloads.HOLDER_CLASSES), self.jobs.PROBE)
        self.assertIn("declared", self.jobs.quartus_workloads.HOLDER_CLASSES)

    def test_cli_peak_gib_must_be_a_positive_whole_number(self):
        for text in ("0", "-2", "1.5", "lots"):
            with self.subTest(text=text), self.assertRaises(SystemExit), \
                    contextlib.redirect_stderr(io.StringIO()):
                self.jobs.main(["run", "--edition", "pro", "--peak-gib", text, "--", "true"])

    def test_cli_run_accepts_standard_as_lite_alias(self):
        marker = Path(self.directory.name) / "standard-started"
        command = "from pathlib import Path; Path(%r).touch()" % str(marker)
        self.assertEqual(self.jobs.main([
            "run", "--edition", "standard", "--", sys.executable, "-c", command,
        ]), 0)
        self.assertTrue(marker.exists(), "standard alias was rejected before the command started")

    def test_the_job_keeps_the_lease_if_the_wrapper_is_killed(self):
        root = Path(self.directory.name)
        started = root / "abrupt-wrapper-child-started"
        finished = root / "abrupt-wrapper-child-finished"
        child_script = root / "abrupt-wrapper-child.py"
        child_script.write_text(
            "import os, sys, time\n"
            "from pathlib import Path\n"
            "Path(sys.argv[1]).write_text(str(os.getpid()))\n"
            "time.sleep(2)\n"
            "Path(sys.argv[2]).touch()\n"
        )
        wrapper_script = root / "abrupt-wrapper.py"
        wrapper_script.write_text(
            "import shutil, sys\n"
            f"sys.path.insert(0, {str(MISTEROSS)!r})\n"
            "from scripts import quartus_jobs, quartus_tools\n"
            f"pools = {{'pro': ({self.pools['pro'][0]!r},), 'lite': ({self.pools['lite'][0]!r},)}}\n"
            "quartus_tools.LEASE_POOLS = {}\n"
            "quartus_tools.DEFAULT_POOL = pools\n"
            "quartus_jobs.ADMISSION_LOCK = " + repr(str(root / "abrupt-admission.lock")) + "\n"
            "quartus_jobs.ADMISSION_WAITERS = " + repr(str(root / "abrupt-waiters")) + "\n"
            "plenty = shutil.disk_usage('/')._replace(free=500 * 1024 ** 3)\n"
            "quartus_jobs.shutil.disk_usage = lambda _path: plenty\n"
            "quartus_jobs._mem_available_kib = lambda: 500 * 1024 ** 2\n"
            f"command = [sys.executable, {str(child_script)!r}, {str(started)!r}, {str(finished)!r}]\n"
            "raise SystemExit(quartus_jobs.run('lite', 'abrupt-wrapper-test', command, sample_seconds=0.05))\n"
        )
        wrapper = subprocess.Popen([sys.executable, str(wrapper_script)],
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        child_pid = None
        try:
            deadline = time.monotonic() + 10
            while not started.exists() and time.monotonic() < deadline:
                if wrapper.poll() is not None:
                    self.fail("run wrapper exited before starting its child")
                time.sleep(0.02)
            self.assertTrue(started.exists(), "run wrapper did not start its child")
            child_pid = int(started.read_text())
            wrapper.kill()
            wrapper.wait(timeout=5)

            busy = subprocess.run(["flock", "-n", self.pools["lite"][0], "true"], check=False)
            self.assertNotEqual(busy.returncode, 0, "the child lost the slot when its wrapper died")
            deadline = time.monotonic() + 10
            while not finished.exists() and time.monotonic() < deadline:
                time.sleep(0.02)
            self.assertTrue(finished.exists(), "the child did not finish after its wrapper died")
            deadline = time.monotonic() + 5
            while True:
                free = subprocess.run(["flock", "-n", self.pools["lite"][0], "true"], check=False)
                if free.returncode == 0 or time.monotonic() >= deadline:
                    break
                time.sleep(0.02)
            self.assertEqual(free.returncode, 0, "the child left its inherited lease locked after exit")
        finally:
            if wrapper.poll() is None:
                wrapper.kill()
                wrapper.wait(timeout=5)
            if child_pid is not None and not finished.exists():
                try:
                    os.kill(child_pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass

    def test_the_peak_counts_descendants_in_their_own_sessions(self):
        # The counterexample for a process-group sum: the memory is held by a
        # grandchild in a new session, as a producer's Quartus stage is.
        run_dir = Path(self.directory.name) / "run2"
        run_dir.mkdir()
        grandchild = "block = bytearray(96 * 1024 * 1024); import time; time.sleep(1.5)"
        code = ("import subprocess, sys; raise SystemExit(subprocess.run([sys.executable, '-c', %r],"
                " start_new_session=True).returncode)") % grandchild
        with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            self.assertEqual(self.jobs.run("lite", "test", [sys.executable, "-c", code], sample_seconds=0.2), 0)
        self.assertGreater(json.loads((run_dir / "peak-rss.json").read_text())["peak_rss_kib"], 96 * 1024)

    def test_the_slot_is_held_until_a_backgrounded_process_exits(self):
        # Codex P1: the launcher exits at once and leaves its compile running.
        started = time.monotonic()
        marker = Path(self.directory.name) / "done"
        self.assertEqual(self.jobs.run("lite", "", ["sh", "-c", f"(sleep 2; touch {marker}) & exit 0"],
                                       sample_seconds=0.2), 0)
        self.assertTrue(marker.exists(), "the slot was released before the background process finished")
        self.assertGreaterEqual(time.monotonic() - started, 2)

    def test_the_slot_is_held_for_an_orphan_with_a_scrubbed_environment(self):
        # Codex P1 at 9b5a6a3cf: the launcher starts an env={} child and exits
        # at once, before any scan; neither the token nor parentage from the
        # dead launcher finds it. The subreaper does.
        marker = Path(self.directory.name) / "orphan-done"
        orphan = f"import time, pathlib; time.sleep(2); pathlib.Path({str(marker)!r}).touch()"
        code = f"import subprocess, sys; subprocess.Popen([sys.executable, '-c', {orphan!r}], env={{}})"
        started = time.monotonic()
        self.assertEqual(self.jobs.run("lite", "", [sys.executable, "-c", code], sample_seconds=0.2), 0)
        self.assertTrue(marker.exists(), "the slot was released while the orphan still ran")
        self.assertGreaterEqual(time.monotonic() - started, 2)

    def test_the_time_cap_stops_every_process_of_the_job(self):
        survivor = Path(self.directory.name) / "survivor"
        with mock.patch.object(self.jobs, "KILL_GRACE_SECONDS", 1):
            code = self.jobs.run("lite", "", ["sh", "-c", f"(sleep 30; touch {survivor}) & sleep 30"],
                                 sample_seconds=0.2, cap_seconds=1)
        self.assertEqual(code, 124)
        time.sleep(0.5)
        self.assertEqual(self.jobs.job_processes("none"), {})
        self.assertFalse(survivor.exists())

    def test_ssh_origins_are_not_credentials(self):
        for url in ("git@github.com:DeanoC/fes.git", "ssh://git@github.com/DeanoC/fes.git",
                    "https://github.com/DeanoC/fes", "https://github.com/DeanoC/fes.git"):
            self.assertFalse(self.jobs.url_has_credentials(url), url)
        for url in ("https://x-access-token:abc@github.com/DeanoC/fes", "https://token@github.com/DeanoC/fes"):
            self.assertTrue(self.jobs.url_has_credentials(url), url)

    def test_run_refuses_a_low_disk_before_starting(self):
        marker = Path(self.directory.name) / "started"
        low = shutil.disk_usage("/")._replace(free=12 * 1024 ** 3)
        with mock.patch.object(self.jobs.shutil, "disk_usage", return_value=low):
            self.assertEqual(self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1), 75)
        self.assertFalse(marker.exists())
        self.assertEqual(qt.flock_holders(self.pools["lite"][0]), set())

    def _watch_pro_stage(self, command, *, run_dir, sample_seconds=0.1, arm=None):
        """Run a Pro job on this thread and record stage values a side thread sees.

        ``run`` installs signal handlers, so it stays on the main thread.
        ``arm``, when set, is called once the lease record exists.
        """
        meta = Path(self.pools["pro"][0] + ".quartus-job.json")
        seen = []
        stop = threading.Event()
        armed = threading.Event()

        def watch():
            while not stop.is_set():
                if meta.is_file():
                    armed.set()
                    try:
                        stage = json.loads(meta.read_text()).get("stage")
                    except (OSError, json.JSONDecodeError):
                        stage = None
                    if stage and (not seen or seen[-1] != stage):
                        seen.append(stage)
                time.sleep(0.02)

        thread = threading.Thread(target=watch)
        thread.start()
        try:
            if arm is not None:
                def wait_and_arm():
                    self.assertTrue(armed.wait(10), "the pro job did not publish a lease record")
                    arm()
                helper = threading.Thread(target=wait_and_arm)
                helper.start()
            with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
                code = self.jobs.run("pro", "stage", command, sample_seconds=sample_seconds)
            if arm is not None:
                helper.join(timeout=15)
        finally:
            stop.set()
            thread.join(timeout=5)
        return code, seen

    def test_the_wrapper_marks_fit_after_ipgenerate_and_returns_for_another(self):
        # argv0 is the tool name the wrapper reads from /proc/pid/cmdline.
        script = (
            "bash -c 'exec -a quartus_ipgenerate sleep 1.0'; "
            "bash -c 'exec -a quartus_syn sleep 1.0'; "
            "bash -c 'exec -a quartus_ipgenerate sleep 1.2'"
        )
        run_dir = Path(self.directory.name) / "stage-run"
        run_dir.mkdir()
        code, seen = self._watch_pro_stage(["bash", "-c", script], run_dir=run_dir)
        self.assertEqual(code, 0)
        self.assertEqual(seen, ["ipgen", "fit", "ipgen"])

    def test_the_wrapper_marks_fit_from_the_flow_log(self):
        run_dir = Path(self.directory.name) / "flow-run"
        run_dir.mkdir()
        log = run_dir / "job.log"

        def write_log():
            log.write_text(
                "Info: Running Quartus Prime IP Generation\n"
                "Info: Quartus Prime IP Generation was successful. 0 errors, 0 warnings\n"
                "Info: Running Quartus Prime Analysis & Synthesis\n")

        code, seen = self._watch_pro_stage(
            ["sleep", "3"], run_dir=run_dir, arm=write_log)
        self.assertEqual(code, 0)
        self.assertIn("fit", seen)

    def test_a_quiet_job_gets_a_heartbeat(self):
        run_dir = Path(self.directory.name) / "quiet"
        run_dir.mkdir()
        with mock.patch.object(self.jobs, "HEARTBEAT_SECONDS", 0.5), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            self.assertEqual(self.jobs.run("lite", "", ["sleep", "1.5"], sample_seconds=0.2), 0)
        self.assertIn("quartus_jobs heartbeat:", (run_dir / "heartbeat").read_text())

    def test_the_remote_program_refuses_a_low_data_volume(self):
        script, _ = self.jobs.remote_script(
            commit="d" * 40, host="powerboat", home="/home/u", edition="lite", label="",
            command=["true"], stamp="s", origin="https://github.com/DeanoC/fes")
        root = Path(self.directory.name)
        fake = root / "bin"
        fake.mkdir()
        (fake / "df").write_text("#!/bin/sh\necho Avail; echo 12G\n")
        (fake / "df").chmod(0o755)
        script = script.replace(self.jobs.PROJECTS, str(root / "projects"))
        with qt.stdin_program():
            result = subprocess.run(["bash", "-s"], env=dict(os.environ, PATH=f"{fake}:{os.environ['PATH']}"),
                                    capture_output=True, text=True, input=script)
        self.assertEqual(result.returncode, 75, result.stderr)
        self.assertIn("refusing", result.stderr)
        self.assertEqual(list((root / "projects/runs").iterdir()), [])

    def test_the_peak_counts_a_descendant_with_a_scrubbed_environment(self):
        # The counterexample for the environment token alone: a producer that
        # runs Quartus under a controlled environment (functional_execution).
        run_dir = Path(self.directory.name) / "scrubbed"
        run_dir.mkdir()
        grandchild = "block = bytearray(96 * 1024 * 1024); import time; time.sleep(1.5)"
        code = ("import subprocess, sys; raise SystemExit(subprocess.run([sys.executable, '-c', %r],"
                " start_new_session=True, env={}).returncode)") % grandchild
        with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            self.assertEqual(self.jobs.run("lite", "test", [sys.executable, "-c", code], sample_seconds=0.2), 0)
        self.assertGreater(json.loads((run_dir / "peak-rss.json").read_text())["peak_rss_kib"], 96 * 1024)

    def test_a_wrapper_error_stops_the_job_before_the_slot_is_released(self):
        # Codex P1 at a089560de: the run directory vanished, the heartbeat
        # write raised, and run unwound over a live job. Any error in the
        # wrapper must now stop and reap the job before the lease unlocks;
        # a record write is best-effort.
        survivor = Path(self.directory.name) / "survivor2"
        run_dir = Path(self.directory.name) / "vanishing"
        run_dir.mkdir()
        boom = RuntimeError("wrapper failure")
        with mock.patch.object(self.jobs, "KILL_GRACE_SECONDS", 1), \
                mock.patch.object(self.jobs, "HEARTBEAT_SECONDS", 0.3), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            run_dir.rmdir()
            # A vanished run directory no longer unwinds the wrapper...
            self.assertEqual(self.jobs.run("lite", "", ["sleep", "1"], sample_seconds=0.2), 0)
            # ...and any other wrapper error stops the whole job first.
            real, calls = self.jobs.job_processes, []

            def failing_once(*args):
                calls.append(1)
                if len(calls) == 6:
                    raise boom
                return real(*args)

            with mock.patch.object(self.jobs, "job_processes", failing_once):
                with self.assertRaises(RuntimeError):
                    self.jobs.run("lite", "", ["sh", "-c", f"(sleep 5; touch {survivor}) & sleep 5"],
                                  sample_seconds=0.2)
        self.assertEqual(qt.flock_holders(self.pools["lite"][0]), set())
        time.sleep(5.5)
        self.assertFalse(survivor.exists(), "a process of the job outlived the released slot")

    def test_admission_counts_what_other_running_jobs_may_still_grow_into(self):
        # Codex P1 at 6db0f20ca: two callers both saw 17 GiB free and both
        # started a 9 GiB job. Admission now reserves each other holder's
        # peak less its current use, under one host-wide lock.
        other = self.pools["pro"][0]
        self.pools["lite"] = (str(Path(self.directory.name) / "lite-a.lock"),)
        qt.DEFAULT_POOL.update(self.pools)
        holder = subprocess.Popen(["flock", other, "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(other) and time.monotonic() < deadline:
            time.sleep(0.05)
        gib = 1024 ** 2
        # 12 GiB available, a Pro holder that has not grown yet (reserves its
        # peak), and a Lite job needing 6: not admitted until memory frees up.
        memory = iter([12 * gib, 12 * gib, 40 * gib])
        with mock.patch.object(self.jobs, "_mem_available_kib", lambda: next(memory)), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0):
            self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1), 0)
            self.assertEqual(next(memory, "drained"), "drained", "admitted before memory was available")

    def test_the_time_cap_covers_the_wait_for_memory(self):
        # Codex P1 at d7af65924: admission could hold a slot forever.
        marker = Path(self.directory.name) / "never-started"
        with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.1):
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1, cap_seconds=0.5)
        self.assertEqual(code, 124)
        self.assertFalse(marker.exists())
        self.assertEqual(qt.flock_holders(self.pools["lite"][0]), set())

    def test_memory_freed_after_the_cap_starts_nothing(self):
        # Codex P1 at 9ead0d308: memory freed between the cap and the next
        # retry admitted a job after its cap.
        marker = Path(self.directory.name) / "after-cap"
        memory = iter([1, 500 * 1024 ** 2])
        with mock.patch.object(self.jobs, "_mem_available_kib", lambda: next(memory, 500 * 1024 ** 2)), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.6):
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1, cap_seconds=0.3)
        self.assertEqual(code, 124)
        self.assertFalse(marker.exists())

    def test_an_exited_launchers_pid_is_not_followed(self):
        # Codex P1 at d7af65924: once the launcher has exited, its pid may be
        # reused; the job set must not take that process in.
        with mock.patch.object(self.jobs, "job_processes", wraps=self.jobs.job_processes) as scanned:
            self.assertEqual(self.jobs.run("lite", "", ["sh", "-c", "sleep 1 & exit 0"], sample_seconds=0.2), 0)
        roots = [call.args[1] for call in scanned.call_args_list]
        self.assertIsNone(roots[-1], "the scan still followed the exited launcher's pid")

    def test_a_holder_of_several_slots_counts_its_memory_once(self):
        # Codex P1 at 9d516bdbf: one runner holding two Lite slots (parallel
        # seeds) with 8 GiB resident may still grow to 2 x 6 = 12 GiB; its
        # RSS was subtracted from each slot's peak separately (reserving 0).
        gib = 1024 ** 2
        with mock.patch.object(qt, "flock_holders", side_effect=lambda path: {4242} if "lite" in path else set()), \
                mock.patch.object(qt, "lease_pool", side_effect=lambda edition, host=None:
                                  ("/x/lite-a.lock", "/x/lite-b.lock") if edition == "lite" else ("/x/pro.lock",)), \
                mock.patch.object(self.jobs, "_tree_rss_kib", return_value=8 * gib):
            self.assertEqual(self.jobs.outstanding_kib("none"), 4 * gib)

    def test_an_exited_launcher_is_never_signalled(self):
        # Codex P1 at 5def89121: the cap signalled process.pid after the
        # launcher had exited, when the number may name another process.
        sent, launched, real = [], [], subprocess.Popen

        def popen(*args, **kwargs):
            launched.append(real(*args, **kwargs))
            return launched[-1]

        with mock.patch.object(self.jobs, "_signal_all", lambda pids, number: sent.append(list(pids))), \
                mock.patch.object(self.jobs.subprocess, "Popen", popen), \
                mock.patch.object(self.jobs, "KILL_GRACE_SECONDS", 0.3):
            code = self.jobs.run("lite", "", ["sh", "-c", "sleep 1.5 & exit 0"], sample_seconds=0.2, cap_seconds=0.6)
        self.assertEqual(code, 124)
        self.assertTrue(sent, "the cap sent nothing")
        self.assertTrue(all(launched[0].pid not in pids for pids in sent), sent)

    def test_nested_holders_count_their_tree_once(self):
        # Codex P1 at dfa0123c9: a run wrapper (pid 100) and its seed child
        # (pid 200) each hold a Lite slot; the child's 8 GiB was counted in
        # both trees. Together they may grow to 12 GiB: 4 GiB outstanding.
        gib = 1024 ** 2
        holders = {"/x/lite-a.lock": {100}, "/x/lite-b.lock": {200}}
        with mock.patch.object(qt, "flock_holders", side_effect=lambda path: holders.get(path, set())), \
                mock.patch.object(qt, "lease_pool", side_effect=lambda edition, host=None:
                                  ("/x/lite-a.lock", "/x/lite-b.lock") if edition == "lite" else ("/x/pro.lock",)), \
                mock.patch.object(self.jobs, "_ancestors_of", side_effect=lambda pid: [100, 1] if pid == 200 else [1]), \
                mock.patch.object(self.jobs, "_tree_rss_kib", side_effect=lambda pid: 8 * gib):
            self.assertEqual(self.jobs.outstanding_kib("none"), 4 * gib)

    def test_a_signal_while_waiting_for_memory_is_a_notified_cancellation(self):
        # Codex P2 at dfa0123c9: the default action killed the wrapper during
        # admission and nothing recorded it.
        run_dir = Path(self.directory.name) / "cancelled"
        run_dir.mkdir()
        timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
        timer.start()
        try:
            with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                    mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.1), \
                    mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
                code = self.jobs.run("lite", "", ["true"], sample_seconds=0.1)
        finally:
            timer.cancel()
        self.assertEqual(code, 128 + signal.SIGTERM)
        self.assertIn('"status": "cancelled"', (run_dir / "result.json").read_text())

    def test_a_stale_waiter_marker_exempts_nobody(self):
        # Codex P1 at f2eae796b: a waiter killed after writing its marker left
        # it behind; a later holder with the same pid was then not counted.
        other = self.pools["pro"][0]
        holder = subprocess.Popen(["flock", other, "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(other) and time.monotonic() < deadline:
            time.sleep(0.05)
        pid = next(iter(qt.flock_holders(other)))
        waiting = Path(self.jobs.ADMISSION_WAITERS)
        waiting.mkdir(exist_ok=True)
        (waiting / str(pid)).write_text("12345")  # another process's start time
        self.assertGreater(self.jobs.outstanding_kib("none"), 8 * 1024 ** 2)
        (waiting / str(pid)).write_text(self.jobs._start_time(pid))
        self.assertEqual(self.jobs.outstanding_kib("none"), 0)

    def test_a_signal_while_the_job_starts_still_stops_the_job(self):
        # Codex P1 at 9b3488e06: SIGTERM between Popen and the relay handlers
        # killed the wrapper and left the job running unleased.
        marker = Path(self.directory.name) / "late-child"
        real = subprocess.Popen

        def popen_then_signalled(*args, **kwargs):
            os.kill(os.getpid(), signal.SIGTERM)
            return real(*args, **kwargs)

        with mock.patch.object(self.jobs.subprocess, "Popen", popen_then_signalled):
            code = self.jobs.run("lite", "", ["sh", "-c", f"sleep 2; touch {marker}"], sample_seconds=0.2)
        self.assertEqual(code, 128 + signal.SIGTERM)
        time.sleep(2.5)
        self.assertFalse(marker.exists(), "the job outlived the wrapper's lease")

    def test_two_waiters_never_reserve_against_each_other(self):
        # Codex P1 at 7fd9ac7e4: two Lite jobs, memory for one. Each counted
        # the other's idle, not-yet-admitted wrapper as a job, and both waited
        # forever. A waiter now marks itself and is not counted.
        root = Path(self.directory.name)
        pools = {"pro": (str(root / "p.lock"),), "lite": (str(root / "a.lock"), str(root / "b.lock"))}
        done = root / "admitted"
        code = textwrap.dedent(f"""
            import sys, time; sys.path.insert(0, {str(MISTEROSS)!r})
            from scripts import quartus_tools as qt, quartus_jobs as jobs
            qt.LEASE_POOLS = {{}}; qt.DEFAULT_POOL = {pools!r}
            jobs.ADMISSION_LOCK = {str(root / "adm.lock")!r}
            jobs.ADMISSION_WAITERS = {str(root / "wait")!r}
            jobs.ADMISSION_RETRY_SECONDS = 0.2
            jobs._mem_available_kib = lambda: 8 * 1024 ** 2
            plenty = jobs.shutil.disk_usage("/")._replace(free=500 * 1024 ** 3)
            jobs.shutil.disk_usage = lambda _path: plenty
            jobs.run("lite", "", ["sh", "-c", "echo x >> {done}; sleep 2"], sample_seconds=0.2)
            """)
        waiters = [subprocess.Popen([sys.executable, "-c", code], stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL) for _ in range(2)]
        try:
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline and (not done.exists() or len(done.read_text().split()) < 2):
                time.sleep(0.1)
            self.assertEqual(len(done.read_text().split()) if done.exists() else 0, 2,
                             "the two waiters deadlocked")
        finally:
            for waiter in waiters:
                waiter.wait(timeout=30)

    def test_a_relayed_signal_is_never_reported_as_success(self):
        # Codex P1 at 6db0f20ca: the command traps SIGTERM and exits 0.
        script = "trap 'exit 0' TERM; sleep 5 & wait"
        timer = threading.Timer(1.0, lambda: os.kill(os.getpid(), signal.SIGTERM))
        timer.start()
        try:
            code = self.jobs.run("lite", "", ["sh", "-c", script], sample_seconds=0.2)
        finally:
            timer.cancel()
        self.assertEqual(code, 128 + signal.SIGTERM)

    def test_cancellation_removes_holder_class_metadata_after_reaping_job(self):
        slot = self.pools["lite"][0]
        timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
        timer.start()
        try:
            code = self.jobs.run("lite", "metadata-cancel", ["sleep", "10"], sample_seconds=0.1)
        finally:
            timer.cancel()

        self.assertEqual(code, 128 + signal.SIGTERM)
        self.assertFalse(self.jobs._holder_metadata_path(slot).exists())

    def test_every_outcome_is_notified(self):
        run_dir = Path(self.directory.name) / "notified"
        run_dir.mkdir()
        sink = Path(self.directory.name) / "notifications"
        with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir),
                                          "FES_QUARTUS_NOTIFY": f"cat >> {sink}"}):
            self.assertEqual(self.jobs.run("lite", "ok", ["true"], sample_seconds=0.1), 0)
            self.assertEqual(self.jobs.run("lite", "bad", ["sh", "-c", "exit 3"], sample_seconds=0.1), 3)
            low = shutil.disk_usage("/")._replace(free=1)
            with mock.patch.object(self.jobs.shutil, "disk_usage", return_value=low):
                self.assertEqual(self.jobs.run("lite", "low", ["true"], sample_seconds=0.1), 75)
        text = sink.read_text()
        for status in ('"finished"', '"failed"', '"refused"'):
            self.assertIn(status, text)
        self.assertIn('"status": "refused"', (run_dir / "result.json").read_text())

    def test_a_cap_that_never_expires_is_refused(self):
        # Codex P2 at c86dc09d0: nan and inf caps never expire.
        for text in ("nan", "inf", "-1", "0"):
            with self.assertRaises(SystemExit), mock.patch("sys.stderr"):
                self.jobs.main(["run", "--edition", "lite", "--cap-minutes", text, "--", "true"])
        for value in (float("nan"), float("inf")):
            with self.assertRaises(SystemExit):
                self.jobs.run("lite", "", ["true"], cap_seconds=value)

    def test_a_cancelled_job_that_ignores_sigterm_is_killed_after_the_grace(self):
        # Codex P2 at 6b0f2a858: cancellation forwarded SIGTERM once and
        # then waited for the cap.
        timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
        timer.start()
        started = time.monotonic()
        try:
            with mock.patch.object(self.jobs, "KILL_GRACE_SECONDS", 1):
                code = self.jobs.run("lite", "", ["sh", "-c", "trap '' TERM; sleep 30"], sample_seconds=0.2)
        finally:
            timer.cancel()
        self.assertNotEqual(code, 0)
        self.assertLess(time.monotonic() - started, 10)

    def test_a_crash_is_a_failure_not_a_cancellation(self):
        # Codex P2 at ce9af05d0: exit 139 (SIGSEGV) was reported cancelled.
        run_dir = Path(self.directory.name) / "crash"
        run_dir.mkdir()
        with mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}):
            self.assertEqual(self.jobs.run("lite", "", ["sh", "-c", "kill -SEGV $$"], sample_seconds=0.1), 139)
        self.assertIn('"status": "failed"', (run_dir / "result.json").read_text())

    def test_a_short_cap_on_a_full_pool_returns_on_time(self):
        # Codex P2 at ce9af05d0: the 2 s slot-wait sleep overran a 1 s cap.
        holder = subprocess.Popen(["flock", self.pools["lite"][0], "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(self.pools["lite"][0]) and time.monotonic() < deadline:
            time.sleep(0.05)
        started = time.monotonic()
        self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1, cap_seconds=0.5), 124)
        self.assertLess(time.monotonic() - started, 1.5)

    def test_run_returns_the_job_exit_code(self):
        self.assertEqual(self.jobs.run("pro", "", ["sh", "-c", "exit 7"], sample_seconds=0.1), 7)

    def probes(self, chip_free, chip_kib, boat_free, boat_kib):
        return {"chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": chip_free, "available_kib": chip_kib},
                "powerboat": {"host": "powerboat", "free": boat_free, "available_kib": boat_kib}}

    def pick(self, edition, probes):
        with mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: probes[host]):
            host, _, ready = self.jobs.pick(edition)
            return host if ready else f"wait:{host}"

    def test_pick_prefers_a_free_slot_with_the_memory_for_a_job(self):
        gib = 1024 ** 2
        self.assertEqual(self.pick("lite", self.probes(0, 20 * gib, 1, 30 * gib)), "powerboat")
        self.assertEqual(self.pick("lite", self.probes(1, 20 * gib, 0, 40 * gib)), "chip-30x0-ai-dev")
        # A free slot without the memory for one job does not count as free.
        self.assertEqual(self.pick("lite", self.probes(1, 2 * gib, 1, 30 * gib)), "powerboat")
        # Pro chooses freely between the hosts (Deano, 21 Nov 2026): more free
        # slots, then more memory.
        self.assertEqual(self.pick("pro", self.probes(1, 15 * gib, 2, 40 * gib)), "powerboat")
        self.assertEqual(self.pick("pro", self.probes(1, 15 * gib, 1, 10 * gib)), "chip-30x0-ai-dev")
        self.assertEqual(self.pick("pro", self.probes(0, 15 * gib, 1, 40 * gib)), "powerboat")
        # Nothing free: not ready; a remote job waits (where the most memory is).
        self.assertEqual(self.pick("pro", self.probes(0, 15 * gib, 0, 40 * gib)), "wait:powerboat")
        # Codex P1: a free slot below the memory threshold is not ready, even
        # when the other host has no free slot.
        self.assertEqual(self.pick("pro", self.probes(1, 5 * gib, 0, 40 * gib)), "wait:powerboat")

    def test_pick_subtracts_other_jobs_memory_reservations(self):
        gib = 1024 ** 2
        probes = self.probes(1, 40 * gib, 1, 30 * gib)
        # Chip has more raw free memory, but its existing Pro job reserves
        # enough that it cannot admit another Pro job. Powerboat can.
        probes["chip-30x0-ai-dev"]["reserved_kib"] = 32 * gib
        self.assertEqual(self.pick("pro", probes), "powerboat")

    def test_pick_uses_the_same_probe_class_and_pool_cap_as_worker_admission(self):
        gib = 1024 ** 2
        probes = {
            "powerboat": {"host": "powerboat", "free": 1, "available_kib": 62 * gib,
                          "reserved_kib": 0, "committed_kib": 26 * gib,
                          "pool_cap_kib": 42 * gib, "host_reserve_kib": 20 * gib,
                          "slots": {"/p": False}},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0,
                                 "available_kib": 23 * gib, "reserved_kib": 0,
                                 "committed_kib": 0, "pool_cap_kib": 15 * gib,
                                 "host_reserve_kib": 8 * gib, "slots": {"/c": True}},
        }
        with mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: probes[host]):
            host, _, ready = self.jobs.pick("pro", command=["quartus_sh", "--version"])
            self.assertEqual((host, ready), ("powerboat", True))

            host, _, ready = self.jobs.pick("pro", command=["quartus_sh", "--flow", "compile", "top"])
            self.assertEqual((host, ready), ("powerboat", False))

    def test_probe_reports_reservations_from_the_other_edition_pool(self):
        # Host selection must use the same cross-edition pool reservations as
        # run's admission check, even before this edition has a holder.
        other = self.pools["pro"][0]
        holder = subprocess.Popen(["flock", other, "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(other) and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertTrue(qt.flock_holders(other), "the test holder did not acquire its slot")

        host = self.jobs.local_host()
        data = self.jobs.probe(host, "lite")
        self.assertNotIn("error", data, data)
        self.assertGreater(data["reserved_kib"], 8 * 1024 ** 2)

    def test_probe_charges_a_declared_holder_its_declared_peak(self):
        slot = self.pools["pro"][0]
        holder = subprocess.Popen(["flock", slot, "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(slot) and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertTrue(qt.flock_holders(slot), "the test holder did not acquire its slot")
        Path(slot + ".quartus-job.json").write_text(json.dumps({
            "schema_version": 1, "pid": holder.pid, "start_time": self.jobs._start_time(holder.pid),
            "edition": "pro", "class": "declared", "reserved_peak_gib": 8,
            "evidence": {"kind": "caller-declared", "declared_peak_gib": 8}}))

        data = self.jobs.probe(self.jobs.local_host(), "pro")
        self.assertNotIn("error", data, data)
        self.assertEqual(data["committed_kib"], 8 * 1024 ** 2)

    def test_remote_waits_rather_than_dispatching_onto_a_host_without_memory(self):
        gib = 1024 ** 2
        rounds = [self.probes(1, 5 * gib, 0, 40 * gib), self.probes(1, 5 * gib, 1, 40 * gib)]
        calls = []

        def probe(host, _edition, timeout=60):
            data = dict(rounds[min(len(calls) // 2, 1)][host], home="/home/u")
            calls.append(host)
            return data

        with mock.patch.object(self.jobs, "probe", probe), mock.patch.object(self.jobs, "REPROBE_SECONDS", 0), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="elsewhere"), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(0)) as launched:
            self.assertEqual(self.jobs.remote("pro", "auto", "HEAD", "", ["true"]), 0)
        self.assertEqual(len(calls), 4, "it dispatched before a host was ready")
        self.assertIn("powerboat", launched.call_args.args[0])

    def wait_message(self, edition, first_round):
        """The line remote prints while it waits on first_round's probes."""
        gib = 1024 ** 2
        ready = {"host": "powerboat", "free": 1, "available_kib": 100 * gib, "home": "/home/u"}
        rounds = [first_round, {"powerboat": ready, "chip-30x0-ai-dev": dict(ready, host="chip-30x0-ai-dev")}]
        calls = []

        def probe(host, _edition, timeout=60):
            calls.append(host)
            return dict(rounds[min((len(calls) - 1) // 2, 1)][host])

        stderr = io.StringIO()
        with mock.patch.object(self.jobs, "probe", probe), mock.patch.object(self.jobs, "REPROBE_SECONDS", 0), \
                contextlib.redirect_stderr(stderr):
            self.jobs._select_host(edition, "auto", float("inf"), "", ["true"], "e" * 40)
        return next(line for line in stderr.getvalue().splitlines() if "probing again" in line)

    def test_the_wait_message_names_busy_slots_and_their_holders(self):
        # 27 Nov 2026: Powerboat had 36 GiB available and both Pro slots held,
        # and the message blamed memory.
        gib = 1024 ** 2
        probes = self.probes(0, 40 * gib, 0, 36 * gib)
        probes["powerboat"]["holders"] = {"/a": [[1000, "quartus_jobs.py run --label b"]], "/b": [[202, ""]]}
        line = self.wait_message("pro", probes)
        self.assertIn("powerboat: no free pro slot (held by pid 202, pid 1000 `quartus_jobs.py run --label b`);",
                      line)
        self.assertIn("chip-30x0-ai-dev: no free pro slot;", line)
        self.assertNotIn("memory", line)

    def test_the_wait_message_shows_available_reserved_and_needed_memory(self):
        gib = 1024 ** 2
        probes = self.probes(1, 30 * gib, 1, 36 * gib)
        probes["chip-30x0-ai-dev"]["reserved_kib"] = 25 * gib
        probes["powerboat"]["reserved_kib"] = 30 * gib
        need_chip = qt.peak_rss_gib("pro", "chip-30x0-ai-dev")
        need_boat = qt.peak_rss_gib("pro", "powerboat")
        line = self.wait_message("pro", probes)
        self.assertIn("chip-30x0-ai-dev: not enough unreserved memory: 5 GiB unreserved "
                      f"(30 GiB available, 25 GiB reserved), {need_chip} GiB needed", line)
        self.assertIn("powerboat: not enough unreserved memory: 6 GiB unreserved "
                      f"(36 GiB available, 30 GiB reserved), {need_boat} GiB needed", line)
        self.assertNotIn("slot", line)

    def test_a_host_with_a_full_data_disk_is_not_ready(self):
        gib = 1024 ** 2
        probes = self.probes(1, 40 * gib, 0, 36 * gib)
        probes["chip-30x0-ai-dev"]["free_disk_gib"] = self.jobs.MIN_FREE_GIB - 1
        self.assertIn("chip-30x0-ai-dev: /data/projects/fes-quartus has 29 GiB free, under 30 GiB",
                      self.wait_message("pro", probes))
        self.assertGreaterEqual(self.jobs.probe(self.jobs.local_host(), "lite")["free_disk_gib"], 0)

    def test_the_wait_message_names_a_probe_error(self):
        gib = 1024 ** 2
        probes = self.probes(0, 40 * gib, 0, 36 * gib)
        probes["chip-30x0-ai-dev"] = {"host": "chip-30x0-ai-dev", "error": "probe failed: timed out"}
        line = self.wait_message("pro", probes)
        self.assertIn("chip-30x0-ai-dev: probe error: probe failed: timed out", line)
        self.assertIn("powerboat: no free pro slot", line)

    def test_the_wait_message_names_both_reasons_when_both_apply(self):
        gib = 1024 ** 2
        line = self.wait_message("pro", self.probes(0, 40 * gib, 0, 4 * gib))
        self.assertIn("powerboat: no free pro slot and not enough unreserved memory: 4 GiB unreserved", line)

    def test_probe_names_the_slot_holders(self):
        slot = self.pools["lite"][0]
        holder = subprocess.Popen(["flock", slot, "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(slot) and time.monotonic() < deadline:
            time.sleep(0.05)
        data = self.jobs.probe(self.jobs.local_host(), "lite")
        self.assertNotIn("error", data, data)
        self.assertEqual(data["free"], 0)
        self.assertIn(holder.pid, [pid for pid, _ in data["holders"][slot]])

    def test_the_remote_program_runs_from_data_under_the_lease(self):
        script, run_dir = self.jobs.remote_script(
            commit="a" * 40, host="chip-30x0-ai-dev", home="/home/u", edition="pro", label="x87 fit",
            command=["python3", "scripts/fit_i386_device.py", "--output", "{run}/fit", "--cache-root={cache}"],
            stamp="20261121T000000Z", origin="https://github.com/DeanoC/fes")
        self.assertRegex(run_dir, r"^/data/projects/fes-quartus/runs/aaaaaaaaaaaa-20261121T000000Z-x87-fit-[0-9a-f]{6}$")
        self.assertNotEqual(self.jobs.remote_script(
            commit="a" * 40, host="chip-30x0-ai-dev", home="/home/u", edition="pro", label="x87 fit",
            command=["true"], stamp="20261121T000000Z", origin="https://github.com/DeanoC/fes")[1], run_dir)
        self.assertIn(f"mkdir {run_dir}\n", script)
        self.assertLess(script.index("df --output=avail"), script.index(f"mkdir {run_dir}"))
        self.assertNotIn("/tmp", script)
        self.assertIn(f"{run_dir}/fit", script)
        self.assertIn("--cache-root=/home/u/fes-toolchain-cache", script)
        self.assertIn("export QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus", script)
        self.assertIn("scripts/quartus_jobs.py run --edition pro --label x87-fit --cap-minutes 240 --", script)
        self.assertNotIn("--stay", script)
        self.assertIn(f"worktree add -q --detach {run_dir}/src " + "a" * 40, script)
        self.assertLess(script.index("git clone -q --bare --filter=blob:none https://github.com/DeanoC/fes "),
                        script.index("fetch -q origin"))
        with qt.stdin_program():
            self.assertEqual(subprocess.run(["bash", "-n", "-s"], input=script, text=True).returncode, 0)
        lite, _ = self.jobs.remote_script(commit="b" * 40, host="powerboat", home="/home/u", edition="lite",
                                         label="", command=["true"], stamp="s", origin="https://example/x")
        self.assertIn("export QUARTUS_ROOTDIR=/home/u/intelFPGA_lite/17.0/quartus", lite)

    def test_a_dispatch_never_changes_the_origin_an_earlier_run_sees(self):
        # 22 Dec 2026: a dispatch spelling origin with .git rewrote the URL
        # under a running seal, whose end-of-build input check then refused it.
        root = Path(self.directory.name)
        git_env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

        def git(*argv):
            return subprocess.run(["git", *argv], env=git_env, check=True, capture_output=True, text=True).stdout.strip()

        work = root / "work"
        git("init", "-q", str(work))
        (work / "sources/misteross").mkdir(parents=True)
        (work / "sources/misteross/input").write_text("x\n")
        git("-C", str(work), "add", ".")
        git("-C", str(work), "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "x")
        commit = git("-C", str(work), "rev-parse", "HEAD")
        git("clone", "-q", "--bare", str(work), str(root / "up/fes.git"))
        plain, dotted = f"file://{root}/up/fes", f"file://{root}/up/fes.git"
        fake = root / "bin"
        fake.mkdir()
        (fake / "df").write_text("#!/bin/sh\necho Avail; echo 400G\n")
        (fake / "df").chmod(0o755)
        runs = []
        # The third dispatch reuses the first one's mirror.
        for origin in (plain, dotted, plain):
            script, run_dir = self.jobs.remote_script(
                commit=commit, host="powerboat", home="/home/u", edition="lite", label="",
                command=["true"], stamp="s", origin=origin)
            setup, found, _ = script.partition("flock -u 9\n")
            self.assertTrue(found)
            with qt.stdin_program():
                result = subprocess.run(["bash", "-s"], input=setup.replace(self.jobs.PROJECTS, str(root / "projects")),
                                        env=dict(git_env, PATH=f"{fake}:{os.environ['PATH']}"),
                                        capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            runs.append((Path(run_dir.replace(self.jobs.PROJECTS, str(root / "projects"))) / "src", origin))
            for tree, expected in runs:
                self.assertEqual(git("-C", str(tree), "remote", "get-url", "--all", "origin"), expected)
                self.assertEqual(git("-C", str(tree), "rev-parse", "HEAD"), commit)
                self.assertEqual(git("-C", str(tree), "status", "--porcelain"), "")
        self.assertEqual(len(list((root / "projects").glob("mirror-*.git"))), 2)

    def test_the_wait_for_a_slot_is_capped_and_cancellable(self):
        # Codex P2 at 7f7121f88: run could wait for a slot forever.
        holder = subprocess.Popen(["flock", self.pools["lite"][0], "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(self.pools["lite"][0]) and time.monotonic() < deadline:
            time.sleep(0.05)
        started = time.monotonic()
        self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1, cap_seconds=1), 124)
        self.assertLess(time.monotonic() - started, 6)
        timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
        timer.start()
        try:
            self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1), 128 + signal.SIGTERM)
        finally:
            timer.cancel()

    def test_admission_sleeps_never_pass_the_cap(self):
        # Codex P2 at 3e1144c04: a 30 s retry sleep overran a short cap.
        with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 30):
            started = time.monotonic()
            self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1, cap_seconds=1), 124)
        self.assertLess(time.monotonic() - started, 5)

    def test_a_named_host_waits_for_the_same_readiness(self):
        # Codex P1 at 7d0c69357: --host skipped the memory check.
        gib = 1024 ** 2
        answers = [{"host": "powerboat", "free": 1, "available_kib": 2 * gib, "home": "/h", "slots": {}},
                   {"host": "powerboat", "free": 1, "available_kib": 40 * gib, "home": "/h", "slots": {}}]
        with mock.patch.object(self.jobs, "probe", side_effect=answers) as probed, \
                mock.patch.object(self.jobs, "REPROBE_SECONDS", 0), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="elsewhere"), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(0)):
            self.assertEqual(self.jobs.remote("pro", "powerboat", "HEAD", "", ["true"]), 0)
        self.assertEqual(probed.call_count, 2, "it launched on a named host below the memory threshold")

    def test_a_probe_that_times_out_or_answers_garbage_is_one_failed_host(self):
        # Codex P2 at 7d0c69357: one bad host aborted the whole pick.
        with mock.patch.object(self.jobs.subprocess, "run",
                               side_effect=subprocess.TimeoutExpired(["ssh"], 60)):
            self.assertIn("error", self.jobs.probe("chip-30x0-ai-dev", "pro"))
        with mock.patch.object(self.jobs.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 0, "not json", "")):
            self.assertIn("error", self.jobs.probe("chip-30x0-ai-dev", "pro"))
        gib = 1024 ** 2
        probes = {"chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "error": "probe failed: timed out"},
                  "powerboat": {"host": "powerboat", "free": 1, "available_kib": 40 * gib}}
        self.assertEqual(self.pick("pro", probes), "powerboat")

    def test_a_commit_on_another_remote_only_is_not_pushed(self):
        # Codex P2: the build host fetches origin, so only origin counts.
        def fake(argv, **_kwargs):
            listed = "  origin/main\n" if "--list" not in argv else ""
            return subprocess.CompletedProcess(argv, 0, listed, "")
        with mock.patch.object(self.jobs.subprocess, "run", side_effect=fake), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="c" * 40 + "\n"):
            with self.assertRaises(SystemExit):
                self.jobs.resolve_pushed("HEAD")

    def test_a_remote_that_fails_before_the_wrapper_is_recorded_and_notified(self):
        # Codex P2 at c39608e8c: setup failures (disk, clone, fetch) left no
        # outcome. The remote program records one, and the caller notifies.
        script, _ = self.jobs.remote_script(
            commit="d" * 40, host="powerboat", home="/home/u", edition="lite", label="",
            command=["true"], stamp="s", origin="https://example.invalid/none")
        root = Path(self.directory.name)
        fake = root / "bin"
        fake.mkdir()
        (fake / "git").write_text("#!/bin/sh\nexit 128\n")
        (fake / "git").chmod(0o755)
        (fake / "df").write_text("#!/bin/sh\necho Avail; echo 400G\n")
        (fake / "df").chmod(0o755)
        script = script.replace(self.jobs.PROJECTS, str(root / "projects"))
        with qt.stdin_program():
            result = subprocess.run(["bash", "-s"], env=dict(os.environ, PATH=f"{fake}:{os.environ['PATH']}"),
                                    capture_output=True, text=True, input=script)
        self.assertNotEqual(result.returncode, 0)
        (run_dir,) = (root / "projects/runs").iterdir()
        self.assertEqual(json.loads((run_dir / "result.json").read_text())["status"], "setup-failed")
        sink = root / "caller-notified"
        with mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "probe", return_value={"host": "powerboat", "free": 1, "home": "/h",
                                                                    "available_kib": 500 * 1024 ** 2, "slots": {}}), \
                mock.patch.object(self.jobs, "local_host", return_value="elsewhere"), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_NOTIFY": f"cat > {sink}"}):
            with mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(255)):
                self.assertEqual(self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"]), 255)
        self.assertIn('"remote-failed"', sink.read_text())

    def test_the_remote_cap_covers_waiting_for_a_host(self):
        # Codex P2 at 7b395e311: remote waited for a host forever.
        busy = {"host": "powerboat", "free": 0, "available_kib": 1, "home": "/h", "slots": {}}
        with mock.patch.object(self.jobs, "probe", return_value=busy), \
                mock.patch.object(self.jobs, "REPROBE_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"):
            started = time.monotonic()
            self.assertEqual(self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"], cap_minutes=0.01), 124)
        self.assertLess(time.monotonic() - started, 10)

    def test_setup_and_the_run_share_one_deadline(self):
        # Codex P2 at 7bfc1b435: setup time was added on top of the cap.
        script, _ = self.jobs.remote_script(
            commit="f" * 40, host="powerboat", home="/h", edition="lite", label="", command=["true"],
            stamp="s", origin="https://example.invalid/x", cap_minutes=5, deadline_epoch=1_000_000)
        self.assertIn("1000000 - $(date +%s)", script)
        self.assertIn("bounded git -C", script)
        self.assertIn("--deadline-epoch 1000000 --", script)
        self.assertNotIn("--stay", script)
        self.assertEqual(self.jobs.run("lite", "", ["true"], deadline_epoch=time.time() - 1), 124)

    def test_the_caller_hears_a_successful_remote(self):
        # Codex P2 at 7bfc1b435: only failures were notified on the caller.
        sink = Path(self.directory.name) / "caller"
        ready = {"host": "powerboat", "free": 1, "available_kib": 500 * 1024 ** 2, "home": "/h", "slots": {}}
        with mock.patch.object(self.jobs, "probe", return_value=ready), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="elsewhere"), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_NOTIFY": f"cat > {sink}"}):
            with mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(0)):
                self.assertEqual(self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"]), 0)
        self.assertIn('"status": "finished"', sink.read_text())

    def remote_with_package(self, code, package=True):
        """A finished remote job on this machine, fetched; (exit code, destination)."""
        ready = {"host": "powerboat", "free": 1, "available_kib": 500 * 1024 ** 2, "home": "/h", "slots": {}}
        root = Path(self.directory.name)
        run_dir, destination = root / "run", root / "copy"
        if package:
            (run_dir / "package/parts").mkdir(parents=True)
            (run_dir / "package/core.fcore").write_bytes(b"sealed")
            (run_dir / "package/core.fcore").chmod(0o444)
            (run_dir / "package/parts").chmod(0o555)
        with mock.patch.object(self.jobs, "probe", return_value=ready), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs, "remote_script", return_value=("", str(run_dir))), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(code)):
            return self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"], fetch=destination), destination

    def test_remote_copies_the_package_back_with_its_modes(self):
        code, copy = self.remote_with_package(0)
        self.assertEqual(code, 0)
        self.assertEqual((copy / "core.fcore").read_bytes(), b"sealed")
        self.assertEqual((copy / "core.fcore").stat().st_mode & 0o777, 0o444)
        self.assertEqual((copy / "parts").stat().st_mode & 0o777, 0o555)

    def test_a_failed_remote_still_copies_what_it_left(self):
        code, copy = self.remote_with_package(3)
        self.assertEqual(code, 3)
        self.assertTrue((copy / "core.fcore").is_file())

    def test_a_remote_without_a_package_to_copy_fails(self):
        code, copy = self.remote_with_package(0, package=False)
        self.assertEqual(code, 1)
        self.assertFalse(copy.exists())

    def test_no_host_answering_is_a_notified_failure(self):
        # Codex P2 at 827ccac13: pick raised before any notification.
        sink = Path(self.directory.name) / "down"
        with mock.patch.object(self.jobs, "probe", side_effect=lambda host, edition, timeout=60:
                               {"host": host, "error": "probe failed: timed out"}), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_NOTIFY": f"cat > {sink}"}):
            real_run = subprocess.run
            with mock.patch.object(self.jobs.subprocess, "run", side_effect=lambda argv, **kw: real_run(argv, **kw)):
                self.assertEqual(self.jobs.remote("lite", "auto", "HEAD", "", ["true"]), 255)
        self.assertIn('"remote-failed"', sink.read_text())

    def test_probes_and_waits_fit_the_time_left(self):
        # Codex P2 at 827ccac13: fixed 60 s probes and sleeps overran a cap.
        timeouts = []
        busy = {"free": 0, "available_kib": 1, "home": "/h", "slots": {}}
        with mock.patch.object(self.jobs, "probe", side_effect=lambda host, edition, timeout=60:
                               timeouts.append(timeout) or dict(busy, host=host)), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"):
            started = time.monotonic()
            self.assertEqual(self.jobs.remote("lite", "auto", "HEAD", "", ["true"], cap_minutes=0.02), 124)
        self.assertLess(time.monotonic() - started, 5)
        self.assertTrue(all(t <= 1.5 for t in timeouts), timeouts)

    def test_a_cancelled_dispatcher_stops_the_remote_run_and_notifies(self):
        # Codex P2 at 502d9f161: a signal during the ssh call killed the
        # dispatcher and left the remote job running, with no notification.
        sink = Path(self.directory.name) / "cancel"
        ready = {"host": "powerboat", "free": 1, "available_kib": 500 * 1024 ** 2, "home": "/h", "slots": {}}
        run_dir = Path(self.directory.name) / "remote-run"
        run_dir.mkdir()
        # Stands in for the remote program: still in setup (a child working,
        # no pid file yet) when the signal comes, as in a slow clone.
        script = (f"sleep 2.5; echo $$ $(cut -d' ' -f22 /proc/$$/stat) > {run_dir}/run.pid; "
                  f"sleep 30 & echo $! > {run_dir}/child; wait")
        with mock.patch.object(self.jobs, "probe", return_value=ready), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs, "remote_script", return_value=(script, str(run_dir))), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_NOTIFY": f"cat > {sink}"}):
            timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
            timer.start()
            try:
                code = self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"])
            finally:
                timer.cancel()
        self.assertEqual(code, 128 + signal.SIGTERM)
        self.assertIn('"status": "cancelled"', sink.read_text())
        time.sleep(0.5)
        for name in ("run.pid", "child"):
            pid = int((run_dir / name).read_text().split()[0])
            alive = Path(f"/proc/{pid}/stat").exists() and Path(f"/proc/{pid}/stat").read_text().split()[2] != "Z"
            self.assertFalse(alive, f"the remote {name} outlived the cancelled dispatcher")

    def test_the_deadline_holds_while_ssh_has_not_started_the_remote_shell(self):
        # Codex P2 at 1406e08bc: a hung ssh kept the dispatcher past its cap.
        ready = {"host": "powerboat", "free": 1, "available_kib": 500 * 1024 ** 2, "home": "/h", "slots": {}}
        with mock.patch.object(self.jobs, "probe", return_value=ready), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs, "KILL_GRACE_SECONDS", -29), \
                mock.patch.object(self.jobs, "remote_script", return_value=("exec sleep 60", "/nonexistent/run")), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"):
            started = time.monotonic()
            self.assertEqual(self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"], cap_minutes=0.03), 124)
        self.assertLess(time.monotonic() - started, 40)

    def test_a_signal_while_choosing_a_host_is_a_notified_cancellation(self):
        sink = Path(self.directory.name) / "cancel-choose"
        busy = {"host": "powerboat", "free": 0, "available_kib": 1, "home": "/h", "slots": {}}
        with mock.patch.object(self.jobs, "probe", return_value=busy), \
                mock.patch.object(self.jobs, "REPROBE_SECONDS", 0.1), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.dict(os.environ, {"FES_QUARTUS_NOTIFY": f"cat > {sink}"}):
            timer = threading.Timer(0.5, lambda: os.kill(os.getpid(), signal.SIGTERM))
            timer.start()
            try:
                code = self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"])
            finally:
                timer.cancel()
        self.assertEqual(code, 128 + signal.SIGTERM)
        self.assertIn('"status": "cancelled"', sink.read_text())

    def test_remote_refuses_an_unpushed_commit(self):
        with mock.patch.object(self.jobs.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 0, "", "")), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="c" * 40 + "\n"):
            with self.assertRaises(SystemExit):
                self.jobs.resolve_pushed("HEAD")

    def test_pick_keeps_local_first_and_spills_to_configured_burst_host(self):
        gib = 1024 ** 2
        probed = []
        table = {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 1, "available_kib": 15 * gib},
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 40 * gib},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib},
        }

        def fake_probe(host, _edition, timeout=60):
            probed.append(host)
            return dict(table[host])

        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, ready = self.jobs.pick("pro", allow_burst=True)
        self.assertEqual(host, "chip-30x0-ai-dev")
        self.assertTrue(ready)
        self.assertNotIn("fes-gcp-burst", probed, "burst host must not be probed while a local slot is free")

        probed.clear()
        table["chip-30x0-ai-dev"]["free"] = 0
        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, ready = self.jobs.pick("pro", allow_burst=True)
        self.assertEqual(host, "fes-gcp-burst")
        self.assertTrue(ready)

        probed.clear()
        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, ready = self.jobs.pick("pro")
        self.assertEqual(host, "powerboat")
        self.assertFalse(ready)
        self.assertNotIn("fes-gcp-burst", probed)

    def test_remote_wakes_burst_host_when_local_hosts_are_full(self):
        gib = 1024 ** 2
        awake = {"flag": False}

        def fake_probe(host, _edition, timeout=60):
            if host in ("powerboat", "chip-30x0-ai-dev"):
                return {"host": host, "free": 0, "available_kib": 30 * gib, "home": "/home/u"}
            if awake["flag"]:
                return {"host": host, "free": 2, "available_kib": 54 * gib, "home": "/home/u"}
            return {"host": host, "error": "probe failed: offline"}

        def fake_wake(host, deadline):
            awake["flag"] = True
            return True

        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "_wake_burst_host", side_effect=fake_wake) as woke, \
                mock.patch.object(self.jobs, "REPROBE_SECONDS", 0), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs.subprocess, "check_output", return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.object(self.jobs, "_dispatch", side_effect=lambda target, script="": fake_dispatch(0)) as launched:
            code = self.jobs.remote("pro", "auto", "HEAD", "", ["true"], allow_burst=True)
        self.assertEqual(code, 0)
        woke.assert_called_once()
        self.assertIn("fes-gcp-burst", launched.call_args.args[0])

    def test_the_de25_vendor_pin_is_read_from_both_board_locks(self):
        filename, digest = self.jobs.load_de25_vendor_archive()
        self.assertEqual(filename, "DE25-Nano_revB_v.1.0.0_ResourcePackage.zip")
        display = tomllib.loads((self.jobs.REPO / self.jobs.DE25_VENDOR_LOCKS[0]).read_text())
        hps = tomllib.loads((self.jobs.REPO / self.jobs.DE25_VENDOR_LOCKS[1]).read_text())
        self.assertEqual((filename, digest), (display["archive"]["file"], display["archive"]["sha256"]))
        self.assertEqual((filename, digest), (hps["archive"]["file"], hps["archive"]["sha256"]))
        root = Path(self.directory.name) / "vendor-repo"
        for relative in self.jobs.DE25_VENDOR_LOCKS:
            destination = root / relative
            destination.parent.mkdir(parents=True, exist_ok=True)
            destination.write_text((self.jobs.REPO / relative).read_text())
        disagreed = root / self.jobs.DE25_VENDOR_LOCKS[1]
        disagreed.write_text(disagreed.read_text().replace(digest, "ab" * 32, 1))
        with self.assertRaisesRegex(ValueError, "different resource archives"):
            self.jobs.load_de25_vendor_archive(root)

    def test_the_vendor_probe_compares_the_lock_digest_on_the_vm(self):
        filename, digest = self.jobs.load_de25_vendor_archive()
        remote = f"{self.jobs.DE25_VENDOR_DIR}/{filename}"
        seen = {}

        def fake_run(command, input=None, capture_output=None, text=None, timeout=None):
            seen["command"] = command
            seen["program"] = input
            return subprocess.CompletedProcess(command, 0, "ok\n", "")

        with mock.patch.object(self.jobs.subprocess, "run", side_effect=fake_run):
            ok, reason = self.jobs.burst_has_de25_vendor("fes-gcp-burst", timeout=5)
        self.assertTrue(ok)
        self.assertEqual(reason, "")
        self.assertEqual(seen["command"][-3:], ["python3", "-", remote, digest][-3:])
        self.assertEqual(seen["command"][-2:], [remote, digest])
        self.assertIn("hashlib", seen["program"])
        self.assertNotIn(digest, seen["program"])

    def test_the_vendor_probe_marks_its_stdin_program_for_the_lease_hook(self):
        # The lease audit hook refuses an ssh whose program comes on stdin
        # unless quartus_jobs marked it as its own.
        marked = []

        def fake_run(command, input=None, capture_output=None, text=None, timeout=None):
            marked.append(getattr(self.jobs.quartus_tools._stdin_programs, "active", 0))
            return subprocess.CompletedProcess(command, 0, "ok\n", "")

        with mock.patch.object(self.jobs.subprocess, "run", side_effect=fake_run):
            ok, _ = self.jobs.burst_has_de25_vendor("fes-gcp-burst", timeout=5)
        self.assertTrue(ok)
        self.assertEqual(len(marked), 1)
        self.assertGreater(marked[0], 0)

    def test_the_vendor_probe_checks_the_current_host_archive_without_ssh(self):
        root = Path(self.directory.name) / "local-vendor"
        root.mkdir()
        archive = root / "fixture.zip"
        archive.write_bytes(b"hermetic DE25 vendor archive")
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        with mock.patch.object(self.jobs, "local_host", return_value="injected-local-host"), \
                mock.patch.object(self.jobs, "DE25_VENDOR_DIR", str(root)), \
                mock.patch.object(self.jobs, "load_de25_vendor_archive", return_value=(archive.name, digest)), \
                mock.patch.object(self.jobs.subprocess, "run") as ssh:
            ok, reason = self.jobs.burst_has_de25_vendor("injected-local-host", timeout=5)
        self.assertTrue(ok)
        self.assertEqual(reason, "")
        ssh.assert_not_called()

    def test_the_local_vendor_probe_rejects_mismatched_and_missing_archives_without_ssh(self):
        root = Path(self.directory.name) / "local-vendor"
        root.mkdir()
        archive = root / "fixture.zip"
        archive.write_bytes(b"wrong archive")
        digest = hashlib.sha256(b"locked archive").hexdigest()
        with mock.patch.object(self.jobs, "local_host", return_value="injected-local-host"), \
                mock.patch.object(self.jobs, "DE25_VENDOR_DIR", str(root)), \
                mock.patch.object(self.jobs, "load_de25_vendor_archive", return_value=(archive.name, digest)), \
                mock.patch.object(self.jobs.subprocess, "run") as ssh:
            ok, mismatch = self.jobs.burst_has_de25_vendor("injected-local-host", timeout=5)
            archive.unlink()
            ok_missing, missing = self.jobs.burst_has_de25_vendor("injected-local-host", timeout=5)
        self.assertFalse(ok)
        self.assertIn("sha256 ", mismatch)
        self.assertIn("does not match vendor.lock.toml", mismatch)
        self.assertFalse(ok_missing)
        self.assertIn("missing:", missing)
        self.assertIn("does not match vendor.lock.toml", missing)
        ssh.assert_not_called()

    def test_the_vendor_probe_reports_a_mismatch_or_a_missing_file(self):
        filename, digest = self.jobs.load_de25_vendor_archive()
        mismatch = f"sha256 {'cd' * 32} != lock {digest}"
        with mock.patch.object(self.jobs.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 1, mismatch, "")):
            ok, reason = self.jobs.burst_has_de25_vendor("fes-gcp-burst", timeout=5)
        self.assertFalse(ok)
        self.assertIn(f"{self.jobs.DE25_VENDOR_DIR}/{filename}", reason)
        self.assertIn("does not match vendor.lock.toml", reason)
        self.assertNotIn("could not check", reason)
        with mock.patch.object(self.jobs.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 1, "missing: no such file", "")):
            ok, missing = self.jobs.burst_has_de25_vendor("fes-gcp-burst", timeout=5)
        self.assertFalse(ok)
        self.assertIn("does not match vendor.lock.toml", missing)
        with mock.patch.object(self.jobs.subprocess, "run", side_effect=subprocess.TimeoutExpired("ssh", 5)):
            ok, offline = self.jobs.burst_has_de25_vendor("fes-gcp-burst", timeout=5)
        self.assertFalse(ok)
        self.assertTrue(offline.startswith("could not check "))

    def test_a_de25_producer_skips_hosts_when_the_vendor_zip_does_not_match(self):
        gib = 1024 ** 2
        probed = []
        table = {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0, "available_kib": 20 * gib, "home": "/home/u"},
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 40 * gib, "home": "/home/u"},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib, "home": "/home/u"},
        }

        def fake_probe(host, _edition, timeout=60):
            probed.append(host)
            return dict(table[host])

        mismatch = (f"{self.jobs.DE25_VENDOR_DIR}/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip on fes-gcp-burst "
                    "does not match vendor.lock.toml (sha256 aa != lock bb)")
        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(False, mismatch)), \
                contextlib.redirect_stderr(io.StringIO()) as logged:
            host, _, ready = self.jobs.pick("pro", command=command, allow_burst=True)
        self.assertIsNone(host)
        self.assertFalse(ready)
        self.assertNotIn("fes-gcp-burst", probed)
        self.assertEqual(set(probed), {"chip-30x0-ai-dev", "powerboat"})
        self.assertIn("not picking fes-gcp-burst for this DE25 producer", logged.getvalue())
        self.assertIn("waiting for an eligible burst host", logged.getvalue())

    def test_a_ready_local_3090_with_the_vendor_zip_is_selected_for_a_de25_job(self):
        gib = 1024 ** 2
        process_table = {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 1,
                                 "available_kib": 54 * gib, "home": "/home/u"},
            "powerboat": {"host": "powerboat", "free": 1,
                          "available_kib": 54 * gib, "home": "/home/u"},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 1,
                              "available_kib": 54 * gib, "home": "/home/u"},
        }
        probed = []

        def injected_process_table(host, _edition, timeout=60):
            probed.append(host)
            return dict(process_table[host])

        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        with mock.patch.object(self.jobs, "probe", side_effect=injected_process_table), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(True, "")):
            host, _, ready = self.jobs.pick("pro", command=command)
        self.assertEqual((host, ready), ("powerboat", True))
        self.assertEqual(set(probed), {"powerboat", "chip-30x0-ai-dev"})

    def test_a_de25_producer_uses_burst_when_the_vendor_zip_matches(self):
        gib = 1024 ** 2
        probed = []
        table = {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0, "available_kib": 20 * gib, "home": "/home/u"},
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 40 * gib, "home": "/home/u"},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib, "home": "/home/u"},
        }

        def fake_probe(host, _edition, timeout=60):
            probed.append(host)
            return dict(table[host])

        command = ["python3", "-m", "boards.de25nano.x87.build"]
        def vendor_status(host, timeout=60):
            return (host == "fes-gcp-burst", "archive is unavailable locally")

        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", side_effect=vendor_status) as checked:
            host, _, ready = self.jobs.pick("pro", command=command, needs_vendor="de25", allow_burst=True)
        self.assertEqual((host, ready), ("fes-gcp-burst", True))
        self.assertIn("fes-gcp-burst", probed)
        checked.assert_called()

    def test_a_non_de25_job_does_not_check_the_vendor_zip(self):
        gib = 1024 ** 2
        table = {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0, "available_kib": 20 * gib},
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 40 * gib},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib},
        }
        with mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: dict(table[host])), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor") as checked:
            host, _, ready = self.jobs.pick("pro", command=["true"], allow_burst=True)
        self.assertEqual((host, ready), ("fes-gcp-burst", True))
        checked.assert_not_called()
        self.assertEqual(self.jobs.resolve_vendor_need(None, ["python3", "-m", "boards.de25nano.x87.build"]), "")
        self.assertEqual(self.jobs.resolve_vendor_need(None, ["bash", "-c", "de25-fit-remote"]), "")
        self.assertEqual(self.jobs.resolve_vendor_need(
            None, ["python3", "boards/de25nano/producers/build_menu_package.py"]), "de25")

    def test_de25_board_control_prototype_declares_vendor_archive(self):
        command = ["python3", "prototypes/de25_board_control/build.py"]
        self.assertEqual(self.jobs.resolve_vendor_need(None, command), "de25")

    def test_hash_sealed_vendor_entrypoints_are_registered_for_both_command_forms(self):
        expected = {
            "boards/de25nano/display/build.py": "de25",
            "boards/de25nano/dreamcast/build.py": "de25",
            "boards/de25nano/hps/build.py": "de25",
            "boards/de25nano/link-proof/build.py": "de25",
            "boards/de25nano/pcp5/fit_boot.py": "de25",
            "boards/de25nano/pcp5/fit_shell.py": "de25",
            "boards/de25nano/scanout/build.py": "de25",
            "boards/de25nano/zx81-hps/build.py": "de25",
            "boards/de25nano/zx81/build.py": "de25",
        }
        self.assertEqual(self.jobs._VENDOR_ENTRYPOINTS, expected)
        with mock.patch.dict(os.environ, {"FES_QUARTUS_NEEDS_VENDOR": ""}):
            for relative, vendor in expected.items():
                path = MISTEROSS / relative
                self.assertTrue(path.is_file(), relative)
                self.assertIsNone(self.jobs._VENDOR_DECL.search(path.read_text(encoding="utf-8")), relative)
                module = relative.removesuffix(".py").replace("/", ".")
                path_command = ["python3", relative]
                module_command = ["python3", "-m", module]
                named_paths = [self.jobs._command_python_files(command)[0].resolve()
                               for command in (path_command, module_command)]
                self.assertEqual(named_paths, [path.resolve(), path.resolve()], relative)
                self.assertEqual(self.jobs.resolve_vendor_need(None, path_command), vendor, relative)
                self.assertEqual(self.jobs.resolve_vendor_need(None, module_command), vendor, relative)

    def test_all_de25_vendor_archive_consumers_are_covered(self):
        consumers = _de25_archive_consumers()
        self.assertEqual(len(DE25_VENDOR_DECLARATION_FLOOR), 24)
        roots = (MISTEROSS / "boards/de25nano", MISTEROSS / "prototypes/de25_board_control")
        declared = {
            path.relative_to(MISTEROSS).as_posix()
            for root in roots for path in root.rglob("*.py")
            if self.jobs._VENDOR_DECL.search(path.read_text(encoding="utf-8"))
        }
        covered = declared | set(self.jobs._VENDOR_ENTRYPOINTS)
        self.assertTrue(consumers)
        self.assertFalse(consumers - covered, sorted(consumers - covered))
        self.assertFalse(DE25_VENDOR_DECLARATION_FLOOR - covered,
                         sorted(DE25_VENDOR_DECLARATION_FLOOR - covered))

        example = MISTEROSS / "boards/de25nano/producers/example.py"
        for source in ("from .build_machine_package import Machine", "from . import build_machine_package"):
            self.assertTrue(_imports_build_machine_package(example, ast.parse(source)), source)

    def test_machine_package_wrappers_declare_the_vendor_zip(self):
        """Every producer that hands off to build_machine_package declares the zip.

        A new wrapper that imports the shared machine producer and omits the
        declaration would be sent to a burst VM that does not have the archive.
        """
        producers = self.jobs.REPO / "sources/misteross/boards/de25nano/producers"
        found = []
        for path in sorted(producers.glob("*.py")):
            if path.name == "build_machine_package.py":
                continue
            text = path.read_text(encoding="utf-8")
            tree = ast.parse(text, filename=str(path))
            if not _imports_build_machine_package(path, tree):
                continue
            found.append(path.name)
            self.assertIsNotNone(self.jobs._VENDOR_DECL.search(text), path.name)
            relative = "boards/de25nano/producers/" + path.name
            self.assertEqual(
                self.jobs.resolve_vendor_need(None, ["python3", relative]), "de25", path.name)
        self.assertTrue({
            "build_atari_st_package.py",
            "build_c64_package.py",
            "build_pc386_package.py",
            "build_pcxt_package.py",
            "build_ramtest_package.py",
        }.issubset(found), found)

    def test_a_named_burst_host_mismatch_falls_back_to_a_local_slot(self):
        gib = 1024 ** 2

        def fake_probe(host, _edition, timeout=60):
            free = 2 if host == "fes-gcp-burst" else 1 if host == "powerboat" else 0
            return {"host": host, "free": free, "available_kib": 40 * gib, "home": "/home/u"}

        mismatch = "archive on fes-gcp-burst does not match vendor.lock.toml (missing: absent)"

        def vendor_status(host, timeout=60):
            return (host in self.jobs.LOCAL_HOSTS, mismatch)

        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", side_effect=vendor_status), \
                contextlib.redirect_stderr(io.StringIO()) as logged:
            selected = self.jobs._select_host(
                "pro", "fes-gcp-burst", time.monotonic() + .01, "menu", command, "e" * 40)
        self.assertEqual(selected[0], "powerboat")
        self.assertIn("not picking fes-gcp-burst", logged.getvalue())

    def test_an_explicit_local_host_is_allowed_when_it_has_the_locked_vendor_archive(self):
        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        gib = 1024 ** 2
        with mock.patch.object(self.jobs, "probe", return_value={
                "host": "chip-30x0-ai-dev", "free": 1, "available_kib": 54 * gib, "home": "/home/u"}), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(True, "")), \
                contextlib.redirect_stderr(io.StringIO()) as logged:
            selected = self.jobs._select_host(
                "pro", "chip-30x0-ai-dev", time.monotonic() + 30, "menu", command, "e" * 40)
        self.assertEqual(selected[0], "chip-30x0-ai-dev")
        self.assertIn("chip-30x0-ai-dev: 1 free pro slot(s)", logged.getvalue())

    def test_de25_local_fallback_works_without_burst_config_or_burst_and_cached_mismatch(self):
        gib = 1024 ** 2
        process_table = {
            "powerboat": {"host": "powerboat", "free": 1, "available_kib": 54 * gib, "home": "/home/u"},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 1,
                                 "available_kib": 54 * gib, "home": "/home/u"},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 1,
                              "available_kib": 54 * gib, "home": "/home/u"},
        }
        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]

        def injected_process_table(host, _edition, timeout=60):
            return dict(process_table[host])

        filename, _digest = self.jobs.load_de25_vendor_archive()
        expected_export = f"export FES_DE25_VENDOR_ARCHIVE={self.jobs.DE25_VENDOR_DIR}/{filename}"
        scenarios = (
            ("unconfigured burst", (), True),
            ("burst not asked for", ("fes-gcp-burst",), False),
            ("cached mismatch", ("fes-gcp-burst",), True),
        )
        for label, burst_hosts, allow_burst in scenarios:
            with self.subTest(label=label):
                self.jobs._VENDOR_BLOCK.clear()
                if label == "cached mismatch":
                    self.jobs._VENDOR_BLOCK["fes-gcp-burst"] = "cached archive mismatch"
                with mock.patch.object(self.jobs, "probe", side_effect=injected_process_table), \
                        mock.patch.object(self.jobs, "active_burst_hosts", return_value=burst_hosts), \
                        mock.patch.object(self.jobs, "burst_has_de25_vendor",
                                          side_effect=lambda host, timeout=60: (host in self.jobs.LOCAL_HOSTS, "")), \
                        mock.patch.object(self.jobs, "REPROBE_SECONDS", 0):
                    selected = self.jobs._select_host(
                        "pro", "auto", time.monotonic() + 5, "menu", command, "e" * 40,
                        allow_burst=allow_burst)
                self.assertEqual(selected[0], "powerboat")
                script, _run = self.jobs.remote_script(
                    commit="e" * 40, host=selected[0], home="/home/u", edition="pro", label="menu",
                    command=command, stamp="20261204T000000Z", origin="https://github.com/DeanoC/fes")
                self.assertIn(expected_export, script)

    def test_remote_de25_mismatch_waits_without_dispatching_locally(self):
        gib = 1024 ** 2
        def fake_probe(host, _edition, timeout=60):
            free = 1 if host in ("powerboat", "chip-30x0-ai-dev") else 2
            return {"host": host, "free": free, "available_kib": 40 * gib, "home": "/home/u"}

        mismatch = "archive on fes-gcp-burst does not match vendor.lock.toml (sha256 aa != lock bb)"
        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        with mock.patch.object(self.jobs, "probe", side_effect=fake_probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(False, mismatch)), \
                mock.patch.object(self.jobs, "REPROBE_SECONDS", 0), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="e" * 40), \
                mock.patch.object(self.jobs, "local_host", return_value="chip-30x0-ai-dev"), \
                mock.patch.object(self.jobs.subprocess, "check_output",
                                  return_value="https://github.com/DeanoC/fes\n"), \
                mock.patch.object(self.jobs, "_dispatch",
                                  side_effect=lambda target, script="": fake_dispatch(0)) as launched, \
                contextlib.redirect_stderr(io.StringIO()) as logged:
            code = self.jobs.remote("pro", "auto", "HEAD", "", command, cap_minutes=.001)
        self.assertEqual(code, 2)
        launched.assert_not_called()
        self.assertIn("no build host has the locked DE25 vendor archive", logged.getvalue())

    def test_a_de25_burst_script_exports_the_locked_vendor_archive(self):
        filename, _digest = self.jobs.load_de25_vendor_archive()
        command = ["python3", "boards/de25nano/producers/build_menu_package.py"]
        script, _run = self.jobs.remote_script(
            commit="a" * 40, host="fes-gcp-burst", home="/home/u", edition="pro", label="menu",
            command=command, stamp="20261121T000000Z", origin="https://github.com/DeanoC/fes")
        self.assertIn(f"export FES_DE25_VENDOR_ARCHIVE={self.jobs.DE25_VENDOR_DIR}/{filename}", script)
        local, _run = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", edition="pro", label="menu",
            command=command, stamp="20261121T000000Z", origin="https://github.com/DeanoC/fes")
        self.assertIn(f"export FES_DE25_VENDOR_ARCHIVE={self.jobs.DE25_VENDOR_DIR}/{filename}", local)
        plain, _run = self.jobs.remote_script(
            commit="a" * 40, host="fes-gcp-burst", home="/home/u", edition="pro", label="",
            command=["true"], stamp="s", origin="https://github.com/DeanoC/fes")
        self.assertNotIn("FES_DE25_VENDOR_ARCHIVE", plain)
        local, _run = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/home/u", edition="pro", label="",
            command=command, stamp="s", origin="https://github.com/DeanoC/fes")
        self.assertIn(f"FES_DE25_VENDOR_ARCHIVE={self.jobs.DE25_VENDOR_DIR}/{filename}", local)
        wrapper, _run = self.jobs.remote_script(
            commit="a" * 40, host="fes-gcp-burst", home="/home/u", edition="pro", label="",
            command=["bash", "-c", "exec de25-fit-remote"], stamp="s",
            origin="https://github.com/DeanoC/fes", needs_vendor="de25")
        self.assertIn(f"export FES_DE25_VENDOR_ARCHIVE={self.jobs.DE25_VENDOR_DIR}/{filename}", wrapper)
        unmarked, _run = self.jobs.remote_script(
            commit="a" * 40, host="fes-gcp-burst", home="/home/u", edition="pro", label="",
            command=["bash", "-c", "exec de25-fit-remote"], stamp="s", origin="https://github.com/DeanoC/fes")
        self.assertNotIn("FES_DE25_VENDOR_ARCHIVE", unmarked)

    def _full_locals(self, gib):
        return {
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0, "available_kib": 20 * gib},
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 40 * gib},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib},
        }

    def test_an_x87_fit_does_not_require_the_vendor_zip(self):
        gib = 1024 ** 2
        command = ["python3", "-m", "boards.de25nano.x87.build"]
        with mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: dict(self._full_locals(gib)[host])), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor") as checked:
            host, _, ready = self.jobs.pick("pro", command=command, allow_burst=True)
        self.assertEqual((host, ready), ("fes-gcp-burst", True))
        checked.assert_not_called()

    def test_a_wrapper_needs_the_vendor_zip_only_when_it_is_declared(self):
        gib = 1024 ** 2
        command = ["bash", "-c", "exec de25-fit-remote"]
        mismatch = "archive on fes-gcp-burst does not match vendor.lock.toml (missing: absent)"
        table = self._full_locals(gib)

        def pick_with(**kwargs):
            with mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: dict(table[host])), \
                    mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                    mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(False, mismatch)) as checked, \
                    contextlib.redirect_stderr(io.StringIO()) as logged:
                host, _, ready = self.jobs.pick("pro", command=command, allow_burst=True, **kwargs)
            return host, ready, checked, logged.getvalue()

        host, ready, checked, logged = pick_with()
        self.assertEqual((host, ready), ("fes-gcp-burst", True))
        checked.assert_not_called()
        self.assertNotIn("falling back", logged)

        host, ready, checked, logged = pick_with(needs_vendor="de25")
        self.assertIsNone(host)
        self.assertFalse(ready)
        checked.assert_called()
        self.assertIn("waiting for an eligible burst host", logged)

        self.jobs._VENDOR_BLOCK.clear()
        with mock.patch.dict(os.environ, {"FES_QUARTUS_NEEDS_VENDOR": "de25"}, clear=False):
            host, ready, checked, logged = pick_with()
        self.assertIsNone(host)
        self.assertFalse(ready)
        checked.assert_called()
        self.assertIn("waiting for an eligible burst host", logged)

    def test_pick_honours_needs_vendor_de25(self):
        with mock.patch.object(self.jobs, "pick", return_value=("powerboat", [], False)) as picked:
            self.jobs.main(["pick", "--edition", "pro", "--needs-vendor", "de25"])
        self.assertEqual(picked.call_args.kwargs["needs_vendor"], "de25")
        self.assertFalse(picked.call_args.kwargs["allow_burst"])
        with mock.patch.object(self.jobs, "pick", return_value=("powerboat", [], False)) as picked:
            self.jobs.main(["pick", "--edition", "pro", "--burst"])
        self.assertTrue(picked.call_args.kwargs["allow_burst"])
        with mock.patch.object(self.jobs, "remote", return_value=0) as dispatched:
            self.jobs.main(["remote", "--edition", "pro", "--no-burst", "--", "true"])
        self.assertFalse(dispatched.call_args.kwargs["allow_burst"])
        gib = 1024 ** 2
        mismatch = "archive on fes-gcp-burst does not match vendor.lock.toml (sha256 aa != lock bb)"
        with mock.patch.object(self.jobs, "probe",
                               lambda host, _edition, timeout=60: dict(self._full_locals(gib)[host])), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "burst_has_de25_vendor", return_value=(False, mismatch)), \
                contextlib.redirect_stderr(io.StringIO()) as logged:
            host, _, ready = self.jobs.pick("pro", needs_vendor="de25", allow_burst=True)
        self.assertIsNone(host)
        self.assertFalse(ready)
        self.assertIn("waiting for an eligible burst host", logged.getvalue())

    def test_a_direct_run_yields_when_another_host_is_ready(self):
        marker = Path(self.directory.name) / "yield-started"
        run_dir = Path(self.directory.name) / "yield-run"
        run_dir.mkdir()
        with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner") as other, \
                mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}), \
                mock.patch("sys.stderr", new_callable=io.StringIO) as err:
            started = time.monotonic()
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, yield_after_seconds=0.1)
        self.assertEqual(code, self.jobs.OTHER_HOST_EXIT)
        self.assertFalse(marker.exists(), "the command started after yielding")
        self.assertEqual(qt.flock_holders(self.pools["lite"][0]), set())
        self.assertTrue(other.called)
        result = json.loads((run_dir / "result.json").read_text())
        self.assertEqual(result["status"], "other-host-ready")
        self.assertEqual(result["exit"], 76)
        self.assertEqual(result["other_host"], "fes-hetzner")
        self.assertIn("fes-hetzner is ready", err.getvalue())
        self.assertIn("quartus_jobs.py remote", err.getvalue())
        self.assertLess(time.monotonic() - started, 3)

    def test_a_direct_run_keeps_waiting_when_no_other_host_is_ready(self):
        marker = Path(self.directory.name) / "wait-then-start"
        memory = {"kib": 1}

        def other(*_args, **_kwargs):
            memory["kib"] = 500 * 1024 ** 2
            return None

        with mock.patch.object(self.jobs, "_mem_available_kib", side_effect=lambda: memory["kib"]), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "other_ready_local_host", side_effect=other) as checked:
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, yield_after_seconds=0.1)
        self.assertEqual(code, 0)
        self.assertTrue(marker.exists())
        self.assertTrue(checked.called, "the wait never asked whether another host was ready")

    def test_a_remote_started_run_does_not_bounce(self):
        marker = Path(self.directory.name) / "remote-started"
        with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner") as other:
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=0.4, yield_after_seconds=0.05,
                                 deadline_epoch=time.time() + 10)
        self.assertEqual(code, 124)
        self.assertFalse(marker.exists())
        other.assert_not_called()
        script, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/h", edition="lite", label="",
            command=["true"], stamp="s", origin="https://example.invalid/x",
            deadline_epoch=1_000_000)
        self.assertIn("quartus_jobs.py run --edition lite --label job --cap-minutes", script)
        self.assertIn("--deadline-epoch 1000000", script)
        self.assertNotIn("--stay", script)

    def test_yield_never_picks_or_wakes_burst(self):
        probed = []
        gib = 1024 ** 2

        def probe(host, edition, timeout=60):
            probed.append(host)
            ready = host == "fes-gcp-burst"
            return {"host": host, "free": 1 if ready else 0, "available_kib": (80 if ready else 1) * gib,
                    "reserved_kib": 0, "home": "/h", "slots": {}, "free_disk_gib": 100}

        with mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs, "probe", side_effect=probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)), \
                mock.patch.object(self.jobs, "_wake_burst_host") as wake:
            host = self.jobs.other_ready_local_host("pro", ["true"], timeout=3)
        self.assertIsNone(host)
        self.assertNotIn("fes-gcp-burst", probed)
        wake.assert_not_called()
        self.assertNotIn("powerboat", probed)

    def test_an_unreachable_host_does_not_fail_or_stall_the_local_wait(self):
        marker = Path(self.directory.name) / "after-unreachable"
        memory = {"kib": 1}
        probed = []

        def probe(host, edition, timeout=60):
            probed.append((host, timeout))
            time.sleep(min(timeout, 0.05))
            return {"host": host, "error": "probe failed: timed out"}

        def mem():
            if probed:
                memory["kib"] = 500 * 1024 ** 2
            return memory["kib"]

        with mock.patch.object(self.jobs, "local_host", return_value="powerboat"), \
                mock.patch.object(self.jobs, "probe", side_effect=probe), \
                mock.patch.object(self.jobs, "_mem_available_kib", side_effect=mem), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "YIELD_PROBE_SECONDS", 0.2):
            started = time.monotonic()
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, yield_after_seconds=0.05)
        self.assertEqual(code, 0)
        self.assertTrue(marker.exists())
        self.assertTrue(probed, "the wait never probed another host")
        self.assertTrue(all(timeout <= 0.2 for _host, timeout in probed), probed)
        self.assertLess(time.monotonic() - started, 3)

    def test_cli_yield_wait_uses_the_environment_when_the_flag_is_omitted(self):
        seen = {}

        def fake_run(edition, label, command, **kwargs):
            seen.update(kwargs)
            return 0

        with mock.patch.object(self.jobs, "run", side_effect=fake_run), \
                mock.patch.dict(os.environ, {self.jobs.YIELD_AFTER_ENV: "12"}, clear=False):
            self.assertEqual(self.jobs.main(["run", "--edition", "lite", "--", "true"]), 0)
        self.assertIsNone(seen["yield_after_seconds"])
        with mock.patch.dict(os.environ, {self.jobs.YIELD_AFTER_ENV: "12"}, clear=False):
            self.assertEqual(self.jobs.resolved_yield_after_seconds(None), 12)
        with mock.patch.object(self.jobs, "run", side_effect=fake_run), \
                mock.patch.dict(os.environ, {self.jobs.YIELD_AFTER_ENV: "12"}, clear=False):
            self.assertEqual(self.jobs.main(
                ["run", "--edition", "lite", "--yield-after-minutes", "1", "--", "true"]), 0)
        self.assertEqual(seen["yield_after_seconds"], 60)

    def test_stay_keeps_waiting_even_when_another_host_is_ready(self):
        marker = Path(self.directory.name) / "stay-started"
        memory = {"kib": 1}

        def mem():
            return memory["kib"]

        timer = threading.Timer(0.25, lambda: memory.update(kib=500 * 1024 ** 2))
        timer.start()
        try:
            with mock.patch.object(self.jobs, "_mem_available_kib", side_effect=mem), \
                    mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                    mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner") as other:
                code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                     cap_seconds=5, stay=True, yield_after_seconds=0.05)
        finally:
            timer.cancel()
        self.assertEqual(code, 0)
        self.assertTrue(marker.exists())
        other.assert_not_called()

    def test_pick_prefers_fes_hetzner_when_it_can_admit_the_job(self):
        gib = 1024 ** 2
        probes = {
            "powerboat": {"host": "powerboat", "free": 3, "available_kib": 40 * gib,
                          "reserved_kib": 0, "home": "/h", "slots": {}},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 1, "available_kib": 15 * gib,
                                 "reserved_kib": 0, "home": "/h", "slots": {}},
            "fes-hetzner": {"host": "fes-hetzner", "free": 1, "available_kib": 100 * gib,
                            "reserved_kib": 0, "home": "/h", "slots": {}},
        }
        with mock.patch.object(self.jobs, "LOCAL_HOSTS",
                               ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")), \
                mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: probes[host]):
            host, _, ready = self.jobs.pick("pro")
        self.assertEqual((host, ready), ("fes-hetzner", True))

        probes["fes-hetzner"]["free"] = 0
        with mock.patch.object(self.jobs, "LOCAL_HOSTS",
                               ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")), \
                mock.patch.object(self.jobs, "probe", lambda host, _edition, timeout=60: probes[host]):
            host, _, ready = self.jobs.pick("pro")
        self.assertEqual((host, ready), ("powerboat", True))

    def test_pick_never_chooses_burst_unless_asked(self):
        gib = 1024 ** 2
        probes = {
            "powerboat": {"host": "powerboat", "free": 0, "available_kib": 1 * gib,
                          "reserved_kib": 0, "home": "/h", "slots": {}},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "free": 0, "available_kib": 1 * gib,
                                 "reserved_kib": 0, "home": "/h", "slots": {}},
            "fes-hetzner": {"host": "fes-hetzner", "free": 0, "available_kib": 1 * gib,
                            "reserved_kib": 0, "home": "/h", "slots": {}},
            "fes-gcp-burst": {"host": "fes-gcp-burst", "free": 2, "available_kib": 54 * gib,
                              "reserved_kib": 0, "home": "/h", "slots": {}},
        }
        probed = []

        def probe(host, edition, timeout=60):
            probed.append(host)
            return dict(probes[host])

        with mock.patch.object(self.jobs, "LOCAL_HOSTS",
                               ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")), \
                mock.patch.object(self.jobs, "probe", side_effect=probe), \
                mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)):
            host, _, ready = self.jobs.pick("pro", allow_burst=False)
        self.assertFalse(ready)
        self.assertNotEqual(host, "fes-gcp-burst")
        self.assertNotIn("fes-gcp-burst", probed)

    def test_a_direct_run_yields_when_waiting_for_a_slot(self):
        marker = Path(self.directory.name) / "slot-yield-started"
        holder = subprocess.Popen(["flock", self.pools["lite"][0], "sleep", "30"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(self.pools["lite"][0]) and time.monotonic() < deadline:
            time.sleep(0.05)
        run_dir = Path(self.directory.name) / "slot-yield-run"
        run_dir.mkdir()
        with mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner") as other, \
                mock.patch.dict(os.environ, {"FES_QUARTUS_RUN_DIR": str(run_dir)}), \
                mock.patch("sys.stderr", new_callable=io.StringIO) as err:
            started = time.monotonic()
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, yield_after_seconds=0.1)
        self.assertEqual(code, self.jobs.OTHER_HOST_EXIT)
        self.assertFalse(marker.exists())
        self.assertTrue(other.called)
        result = json.loads((run_dir / "result.json").read_text())
        self.assertEqual(result["status"], "other-host-ready")
        self.assertEqual(result["other_host"], "fes-hetzner")
        self.assertIn("waited for a slot", err.getvalue())
        self.assertLess(time.monotonic() - started, 4)

    def test_stay_keeps_waiting_for_a_slot(self):
        marker = Path(self.directory.name) / "stay-slot-started"
        holder = subprocess.Popen(["flock", self.pools["lite"][0], "sleep", "0.4"])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.terminate)
        deadline = time.monotonic() + 10
        while not qt.flock_holders(self.pools["lite"][0]) and time.monotonic() < deadline:
            time.sleep(0.05)
        with mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner") as other:
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, stay=True, yield_after_seconds=0.05)
        self.assertEqual(code, 0)
        self.assertTrue(marker.exists())
        other.assert_not_called()

    def test_allow_yield_lets_a_remote_started_run_bounce(self):
        marker = Path(self.directory.name) / "allow-yield-started"
        with mock.patch.object(self.jobs, "_mem_available_kib", return_value=1), \
                mock.patch.object(self.jobs, "ADMISSION_RETRY_SECONDS", 0.05), \
                mock.patch.object(self.jobs, "other_ready_local_host", return_value="fes-hetzner"):
            code = self.jobs.run("lite", "", ["touch", str(marker)], sample_seconds=0.1,
                                 cap_seconds=5, yield_after_seconds=0.05,
                                 deadline_epoch=time.time() + 10, allow_yield=True)
        self.assertEqual(code, self.jobs.OTHER_HOST_EXIT)
        self.assertFalse(marker.exists())

    def test_remote_script_feature_detects_allow_yield_and_the_claim_env(self):
        script, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/h", edition="lite", label="",
            command=["true"], stamp="s", origin="https://example.invalid/x",
            deadline_epoch=1_000_000, allow_yield=True, claim_id="0123456789abcdef")
        self.assertIn("run --help", script)
        self.assertIn("--allow-yield", script)
        self.assertIn(self.jobs.DISPATCH_CLAIM_ENV, script)
        help_text = subprocess.check_output(
            [sys.executable, str(MISTEROSS / "scripts/quartus_jobs.py"), "run", "--help"], text=True)
        self.assertIn("--allow-yield", help_text)
        self.assertIn(self.jobs.DISPATCH_CLAIM_ENV, help_text)
        self.assertNotIn("--stay", script)
        self.assertIn("--deadline-epoch 1000000", script)
        older, _ = self.jobs.remote_script(
            commit="a" * 40, host="powerboat", home="/h", edition="lite", label="",
            command=["true"], stamp="s", origin="https://example.invalid/x",
            deadline_epoch=1_000_000)
        self.assertNotIn("--allow-yield", older)
        self.assertNotIn("run --help", older)
        self.assertIn("--deadline-epoch 1000000 --", older)
        with qt.stdin_program():
            self.assertEqual(subprocess.run(["bash", "-n", "-s"], input=script, text=True).returncode, 0)

    def test_remote_retries_another_local_host_after_exit_76(self):
        seen = []

        def select(edition, asked, deadline, label, command, commit, **kwargs):
            host = "chip-30x0-ai-dev" if "powerboat" in kwargs["exclude"] else "powerboat"
            seen.append((host, kwargs["exclude"], kwargs.get("allow_burst")))
            return host, [{"host": host, "home": "/fake", "free": 1,
                           "available_kib": 40 * 1024 ** 2, "workload": {"reserved_peak_gib": 1}}]

        def process(code):
            child = mock.Mock()
            child.poll.return_value = code
            child.returncode = code
            return child

        with mock.patch.object(self.jobs, "_select_host", side_effect=select), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="a" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output",
                                  return_value="https://example.invalid/repo"), \
                mock.patch.object(self.jobs, "remote_script", return_value=("script", "/fake/run")), \
                mock.patch.object(self.jobs, "local_host", return_value="none"), \
                mock.patch.object(self.jobs, "notify"), \
                mock.patch.object(self.jobs, "_dispatch",
                                  side_effect=[process(self.jobs.OTHER_HOST_EXIT), process(0)]) as dispatch:
            self.assertEqual(self.jobs.remote("lite", "auto", "HEAD", "", ["true"]), 0)
        self.assertEqual(dispatch.call_count, 2)
        self.assertEqual(seen[0][0], "powerboat")
        self.assertEqual(seen[1][0], "chip-30x0-ai-dev")
        self.assertIn("powerboat", seen[1][1])
        self.assertFalse(seen[1][2])

    def test_remote_does_not_fail_over_a_named_host_on_exit_76(self):
        child = mock.Mock()
        child.poll.return_value = self.jobs.OTHER_HOST_EXIT
        child.returncode = self.jobs.OTHER_HOST_EXIT
        with mock.patch.object(self.jobs, "_select_host",
                               return_value=("powerboat", [{"host": "powerboat", "home": "/fake",
                                                            "workload": {"reserved_peak_gib": 1}}])), \
                mock.patch.object(self.jobs, "resolve_pushed", return_value="a" * 40), \
                mock.patch.object(self.jobs.subprocess, "check_output",
                                  return_value="https://example.invalid/repo"), \
                mock.patch.object(self.jobs, "remote_script", return_value=("script", "/fake/run")), \
                mock.patch.object(self.jobs, "local_host", return_value="none"), \
                mock.patch.object(self.jobs, "notify"), \
                mock.patch.object(self.jobs, "_dispatch", return_value=child) as dispatch:
            self.assertEqual(self.jobs.remote("lite", "powerboat", "HEAD", "", ["true"]),
                             self.jobs.OTHER_HOST_EXIT)
        self.assertEqual(dispatch.call_count, 1)

    def _run_three_host_yield_fallback(self, *, probes, allow_burst=False,
                                        needs_toolchain=None, needs_vendor=None,
                                        extra_patches=()):
        seen_allow_yield = []

        def fake_script(*, host, allow_yield=False, **kwargs):
            seen_allow_yield.append((host, allow_yield))
            return "script", f"/fake/{host}"

        def process(code):
            child = mock.Mock()
            child.poll.return_value = code
            child.returncode = code
            return child

        with contextlib.ExitStack() as stack:
            stack.enter_context(mock.patch.object(
                self.jobs, "LOCAL_HOSTS", ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")))
            stack.enter_context(mock.patch.object(
                self.jobs, "probe", side_effect=lambda host, _ed, timeout=60: dict(probes[host])))
            stack.enter_context(mock.patch.object(self.jobs, "resolve_pushed", return_value="a" * 40))
            stack.enter_context(mock.patch.object(
                self.jobs.subprocess, "check_output", return_value="https://example.invalid/repo"))
            stack.enter_context(mock.patch.object(self.jobs, "remote_script", side_effect=fake_script))
            stack.enter_context(mock.patch.object(self.jobs, "local_host", return_value="none"))
            notified = stack.enter_context(mock.patch.object(self.jobs, "notify"))
            dispatch = stack.enter_context(mock.patch.object(
                self.jobs, "_dispatch",
                side_effect=[process(self.jobs.OTHER_HOST_EXIT),
                             process(self.jobs.OTHER_HOST_EXIT),
                             process(0)]))
            for ctx in extra_patches:
                stack.enter_context(ctx)
            code = self.jobs.remote("lite", "auto", "HEAD", "", ["true"],
                                    allow_burst=allow_burst, needs_toolchain=needs_toolchain,
                                    needs_vendor=needs_vendor)
        return code, seen_allow_yield, dispatch, notified

    def test_remote_yield_falls_back_to_stay_when_remaining_local_host_is_offline(self):
        gib = 1024 ** 2
        probes = {
            "powerboat": {"host": "powerboat", "home": "/fake", "free": 1, "available_kib": 40 * gib},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "home": "/fake", "free": 1,
                                 "available_kib": 40 * gib},
            "fes-hetzner": {"host": "fes-hetzner", "error": "ssh: connect failed"},
        }
        code, seen_allow_yield, dispatch, notified = self._run_three_host_yield_fallback(probes=probes)
        self.assertEqual(code, 0)
        self.assertEqual(dispatch.call_count, 3)
        self.assertEqual(seen_allow_yield, [
            ("powerboat", True),
            ("chip-30x0-ai-dev", True),
            ("powerboat", False),
        ])
        self.assertNotIn(255, [call.args[0]["exit"] for call in notified.call_args_list])

    def test_remote_yield_falls_back_to_stay_when_remaining_local_host_is_ineligible(self):
        gib = 1024 ** 2
        probes = {
            "powerboat": {"host": "powerboat", "home": "/fake", "free": 1, "available_kib": 40 * gib},
            "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "home": "/fake", "free": 1,
                                 "available_kib": 40 * gib},
            "fes-hetzner": {"host": "fes-hetzner", "home": "/fake", "free": 1, "available_kib": 40 * gib},
        }
        with self.subTest("missing_toolchain"):
            code, seen_allow_yield, dispatch, _ = self._run_three_host_yield_fallback(
                probes=probes,
                needs_toolchain="pc386",
                extra_patches=(mock.patch.object(
                    self.jobs, "host_has_pc386_toolchain",
                    side_effect=lambda host, *a, **k: (host != "fes-hetzner", "missing")),),
            )
            self.assertEqual(code, 0)
            self.assertEqual(dispatch.call_count, 3)
            self.assertEqual(seen_allow_yield, [
                ("powerboat", True),
                ("chip-30x0-ai-dev", True),
                ("powerboat", False),
            ])
        with self.subTest("missing_vendor"):
            code, seen_allow_yield, dispatch, _ = self._run_three_host_yield_fallback(
                probes=probes,
                needs_vendor="de25",
                extra_patches=(mock.patch.object(
                    self.jobs, "burst_has_de25_vendor",
                    side_effect=lambda host, timeout=30: (host != "fes-hetzner", "archive is unavailable locally")),),
            )
            self.assertEqual(code, 0)
            self.assertEqual(dispatch.call_count, 3)
            self.assertEqual(seen_allow_yield, [
                ("powerboat", True),
                ("chip-30x0-ai-dev", True),
                ("powerboat", False),
            ])

    def test_remote_yield_with_allow_burst_does_not_wake_burst_when_remaining_local_is_offline(self):
        gib = 1024 ** 2
        for case, hetzner in (
            ("offline", {"host": "fes-hetzner", "error": "ssh: connect failed"}),
            ("busy", {"host": "fes-hetzner", "home": "/fake", "free": 0, "available_kib": 40 * gib}),
        ):
            probes = {
                "powerboat": {"host": "powerboat", "home": "/fake", "free": 1, "available_kib": 40 * gib},
                "chip-30x0-ai-dev": {"host": "chip-30x0-ai-dev", "home": "/fake", "free": 1,
                                     "available_kib": 40 * gib},
                "fes-hetzner": hetzner,
                "fes-gcp-burst": {"host": "fes-gcp-burst", "home": "/fake", "free": 1,
                                  "available_kib": 54 * gib},
            }
            with self.subTest(case), \
                    mock.patch.object(self.jobs, "_wake_burst_host", return_value=True) as woke:
                code, seen_allow_yield, dispatch, _ = self._run_three_host_yield_fallback(
                    probes=probes,
                    allow_burst=True,
                    extra_patches=(
                        mock.patch.object(self.jobs, "active_burst_hosts", return_value=("fes-gcp-burst",)),
                    ),
                )
                woke.assert_not_called()
                self.assertEqual(code, 0)
                self.assertEqual(dispatch.call_count, 3)
                self.assertEqual(seen_allow_yield, [
                    ("powerboat", True),
                    ("chip-30x0-ai-dev", True),
                    ("powerboat", False),
                ])

    def test_a_live_dispatch_claim_counts_as_a_used_slot_and_reserved_memory(self):
        claims = Path(self.jobs.DISPATCH_CLAIMS)
        claims.mkdir()
        (claims / "0123456789abcdef.json").write_text(json.dumps({
            "edition": "lite", "peak_gib": 6, "expires": time.time() + 60}))
        data = self.jobs.probe(self.jobs.local_host(), "lite")
        self.assertNotIn("error", data, data)
        self.assertEqual(data["claimed_slots"], 1)
        self.assertEqual(data["free"], 0)
        self.assertGreaterEqual(data["reserved_kib"], 6 * 1024 ** 2)
        standard = self.jobs.probe(self.jobs.local_host(), "standard")
        self.assertNotIn("error", standard, standard)
        self.assertEqual(standard["claimed_slots"], 1)
        self.assertEqual(standard["free"], 0)

        (claims / "0123456789abcdef.json").write_text(json.dumps({
            "edition": "lite", "peak_gib": 6, "expires": time.time() - 1}))
        expired = self.jobs.probe(self.jobs.local_host(), "lite")
        self.assertNotIn("error", expired, expired)
        self.assertEqual(expired["claimed_slots"], 0)
        self.assertEqual(expired["free"], 1)
        self.assertFalse((claims / "0123456789abcdef.json").exists())

    def test_run_clears_its_dispatch_claim_once_it_holds_the_slot(self):
        claims = Path(self.jobs.DISPATCH_CLAIMS)
        claims.mkdir()
        claim = claims / "0123456789abcdef.json"
        claim.write_text(json.dumps({"edition": "lite", "peak_gib": 6, "expires": time.time() + 60}))
        with mock.patch.dict(os.environ, {self.jobs.DISPATCH_CLAIM_ENV: "0123456789abcdef"}):
            self.assertEqual(self.jobs.run("lite", "", ["true"], sample_seconds=0.1), 0)
        self.assertFalse(claim.exists())

    def test_place_dispatch_claim_writes_an_expiring_file_on_this_host(self):
        with mock.patch.object(self.jobs, "place_dispatch_claim", self._place_dispatch_claim), \
                mock.patch.object(self.jobs, "release_dispatch_claim", self._release_dispatch_claim):
            claim_id = self.jobs.place_dispatch_claim(self.jobs.local_host(), "lite", 6, ttl=30)
            self.assertTrue(self.jobs.DISPATCH_CLAIM_ID.fullmatch(claim_id))
            row = json.loads(Path(self.jobs._claim_path(claim_id)).read_text())
            self.assertEqual(row["edition"], "lite")
            self.assertEqual(row["peak_gib"], 6)
            self.assertGreater(row["expires"], time.time())
            self.jobs.release_dispatch_claim(self.jobs.local_host(), claim_id)
            self.assertFalse(Path(self.jobs._claim_path(claim_id)).exists())


class PoolTests(unittest.TestCase):
    def test_every_committed_quartus_lock_names_a_licensed_digest(self):
        names = subprocess.check_output(["git", "-C", str(REPO), "ls-files", "*quartus.lock"], text=True).split()
        self.assertTrue(names)
        for name in names:
            quartus = tomllib.loads((REPO / name).read_text())["quartus"]
            self.assertEqual(qt.LICENSED_QUARTUS_SH.get(quartus["quartus_sh_sha256"]),
                             qt.edition_class(quartus["edition"]), name)

    def test_each_host_pool_fits_its_ram_budget(self):
        for host, pools in qt.LEASE_POOLS.items():
            ram, reserve = qt.HOST_RAM_GIB[host]
            budget = ram - reserve
            # A slot shared by both editions (chip's legacy lock) is one job.
            peak = {}
            for edition in ("lite", "pro"):
                for path in pools[edition]:
                    peak[path] = max(peak.get(path, 0), qt.HOST_PEAK_RSS_GIB[host][edition])
            for path, gib in peak.items():
                self.assertLessEqual(gib, budget, f"{host} {path} does not fit beside the reserve")
            pro_sum = sum(peak[path] for path in pools["pro"])
            # Every Pro slot at the measured peak fits in physical RAM.
            self.assertLessEqual(pro_sum, ram, host)
            full = sum(peak.values())
            if host == "chip-30x0-ai-dev":
                self.assertLessEqual(full, budget, host)
            elif host == "fes-gcp-burst":
                # Two DE25 Pro jobs (26 GiB each) fit beside the 8 GiB reserve.
                # The full mix with every Lite slot does not; admit() refuses it.
                self.assertLessEqual(pro_sum, budget, host)
                self.assertGreater(full, budget, host)
            elif host == "powerboat":
                # Two Pro jobs at the ipgen peak fit in RAM (checked above)
                # and not beside the harness reserve. After IP generation the
                # first job books the fit peak, and that plus one new ipgen
                # peak fits in the reserve budget.
                fit = min(qt.DEFAULT_PRO_FIT_PEAK_GIB, qt.HOST_PEAK_RSS_GIB[host]["pro"])
                ipgen = qt.HOST_PEAK_RSS_GIB[host]["pro"]
                self.assertGreater(pro_sum, budget, host)
                self.assertGreater(full, budget, host)
                self.assertGreater(ipgen + ipgen, budget, host)
                self.assertLessEqual(fit + ipgen, budget, host)

    def test_every_pool_ends_with_its_legacy_lander_lock(self):
        self.assertEqual(qt.LEASE_POOLS["chip-30x0-ai-dev"]["pro"][-1], "/tmp/lander-quartus-3090.lock")
        self.assertEqual(qt.LEASE_POOLS["chip-30x0-ai-dev"]["lite"][-1], "/tmp/lander-quartus-3090.lock")
        self.assertEqual(qt.LEASE_POOLS["powerboat"]["pro"][-1], "/tmp/lander-quartus-powerboat-pro.lock")
        self.assertEqual(qt.LEASE_POOLS["powerboat"]["lite"][-1], "/tmp/lander-quartus-lite.lock")

    def test_burst_host_is_protected_by_ssh_audit_hook(self):
        with self.assertRaises(qt.QuartusLeaseError):
            qt._check_remote_quartus(["ssh", "fes-gcp-burst", "/data/altera_pro/26.3/quartus/bin/quartus_fit", "top"])


if __name__ == "__main__":
    unittest.main()
