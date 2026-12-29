#!/usr/bin/env python3
"""Per-file licence scan and publish gate for MiSTer ports (ADR 0011 D6).

A port compiles its Quartus project's files (files.qip and the QIP files it
names) against the FES DE25 MiSTer shell, which replaces upstream sys/. Every
compiled file outside sys/ needs a known licence before the port may be
published:

* an SPDX-License-Identifier line, or a recognised licence header, decides a
  file's licence;
* a file with neither takes the port's declared repository licence
  (fes/port.toml `[licence] default`) only when the repository carries a
  licence text at its root, and the record says it came from there;
* fes/port.toml `[[licence.overrides]]` names a file's licence by hand, with a
  reason, for headers the scanner cannot read;
* a memory file (.mif, .hex, .mem and the like) needs its own licence line, or an
  override that says where it comes from. The repository licence is not enough:
  such files are often dumps of somebody's ROM.

A memory file that the HDL loads by name must be listed in the project too, as
MIF_FILE or HEX_FILE. The gate finds one when a string in the compiled HDL
names a file of the repository. It doesn't see a name that the HDL puts
together from parts, or a ROM written out as HDL code.

Blocked: a compiled file with no licence, any non-commercial or
no-redistribution terms, and GPL-2.0-only code, which cannot be combined with
the GPL-3.0-or-later shell.
`scan` writes fes/licenses.json; `check` fails when the committed record is
stale or the gate refuses. No legal advice is implied: these are the
conservative classes the plan agreed, and anything unusual goes to Deano.
"""
import argparse
import json
from pathlib import Path, PurePosixPath
import re
import sys
import tomllib

RECORD = "fes/licenses.json"
PORT_FILE = "fes/port.toml"
RECORD_FORMAT = 1
# Licences a published port may contain. Everything else is refused.
ALLOWED = frozenset({
    "GPL-2.0-only", "GPL-2.0-or-later", "GPL-3.0-only", "GPL-3.0-or-later",
    "LGPL-2.1-only", "LGPL-2.1-or-later", "LGPL-3.0-only", "LGPL-3.0-or-later",
    "MIT", "BSD-2-Clause", "BSD-3-Clause", "ISC", "Apache-2.0", "Unlicense", "CC0-1.0",
    "LicenseRef-public-domain",
})
# The FES DE25 MiSTer shell every port links against (its sys/ derives from
# Template_MiSTer, GPL-3.0-or-later), so it counts in every port's gate.
SHELL_LICENSE = "GPL-3.0-or-later"
GPL3 = frozenset({"GPL-3.0-only", "GPL-3.0-or-later", "LGPL-3.0-only", "LGPL-3.0-or-later", "Apache-2.0"})
# Root files that make a repository-wide licence statement.
ROOT_LICENCE_FILES = ("LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING", "COPYING.txt", "gpl.txt", "GPL.txt",
                      "gpl-3.0.txt", "gpl-2.0.txt", "LICENSE.GPL")
SOURCE_KINDS = ("VERILOG_FILE", "SYSTEMVERILOG_FILE", "VHDL_FILE", "VERILOG_INCLUDE_FILE", "MIF_FILE",
                "HEX_FILE", "QIP_FILE")
# Kinds that bring no source into the build: constraints, and the IP
# generator's own leftovers (.cmp, .ppf).
OTHER_KINDS = ("SDC_FILE", "MISC_FILE")
SHELL_DIRECTORY = "sys"
HDL_SUFFIXES = (".v", ".sv", ".vh", ".svh", ".inc", ".vhd", ".vhdl")
VHDL_SUFFIXES = (".vhd", ".vhdl")
HEADER_BYTES = 8192

_ASSIGNMENT = re.compile(r"^\s*set_global_assignment\s+-name\s+(\w+)\s+(.+?)\s*$")
_QIP_PATH = re.compile(r"^\[\s*file\s+join\s+\$::quartus\(qip_path\)\s+(.+?)\s*\]$")
_SPDX = re.compile(r"SPDX-License-Identifier:\s*([A-Za-z0-9.+()\- ]+?)\s*(?:\*/|-->|$)", re.MULTILINE)
_SPDX_ID = re.compile(r"^[A-Za-z0-9][A-Za-z0-9.+-]*$")
_COPYRIGHT = re.compile(r"(?i)^\W*(copyright\s*(?:\(c\)|©)?\s*.+?)\s*$")
_BLOCKED_TERMS = re.compile(r"(?i)non[- ]?commercial|not\s+for\s+commercial|commercial\s+use\s+is\s+(?:not\s+)?"
                            r"(?:prohibited|forbidden|not\s+permitted)|no\s+redistribution|may\s+not\s+be\s+"
                            r"(?:redistributed|distributed|sold)")
# Comments go first, so a name in one doesn't count.
_VERILOG_STRING = re.compile(r'//[^\n]*|/\*.*?\*/|(?P<include>`include\s*)?"(?P<text>(?:\\.|[^"\\\n])*)"', re.DOTALL)
_VHDL_STRING = re.compile(r'--[^\n]*|\'"\'|(?P<include>(?!))?"(?P<text>[^"\n]*)"')


class LicenceError(ValueError):
    pass


def compiled_files(tree, project):
    """The files a port's Quartus project compiles, outside the shell's sys/."""
    tree = Path(tree)
    top = f"{project}.sv"
    if not (tree / top).is_file():
        raise LicenceError(f"emu top {top} is missing")
    files, seen = {top}, set()

    def visit(qip):
        if qip in seen:
            return
        seen.add(qip)
        path = tree / qip
        if not path.is_file():
            raise LicenceError(f"{qip} is missing")
        base = PurePosixPath(qip).parent
        for line in path.read_text(errors="replace").splitlines():
            match = _ASSIGNMENT.match(line)
            if not match or not match.group(1).endswith("_FILE") or match.group(1) in OTHER_KINDS:
                continue
            if match.group(1) not in SOURCE_KINDS:
                # Skipping it would publish a file whose licence nobody read.
                raise LicenceError(f"{qip} lists {match.group(2)} as {match.group(1)}, which the licence scan "
                                   f"does not read; list it by its own kind, such as VERILOG_FILE or VHDL_FILE")
            value = match.group(2).strip().strip('"')
            joined = _QIP_PATH.match(value)
            relative = PurePosixPath(joined.group(1).strip().strip('"')) if joined else PurePosixPath(value)
            # qip_path joins are relative to the QIP file; plain paths to the project.
            name = safe_relative(base / relative if joined else relative)
            if name.split("/", 1)[0] == SHELL_DIRECTORY:
                continue
            if match.group(1) == "QIP_FILE":
                visit(name)
            else:
                files.add(name)

    visit("files.qip")
    return sorted(files)


def memory_files(tree, compiled):
    """{memory file: the HDL file that names it, or None when only the project does}

    HDL loads one with $readmemh, init_file, ram_init_file, or a parameter that
    ends up in one of them."""
    tree = Path(tree)
    files, by_name = set(), {}
    for path in tree.rglob("*"):
        relative = path.relative_to(tree)
        if relative.parts[0] not in (SHELL_DIRECTORY, ".git") and path.is_file():
            files.add(relative.as_posix())
            by_name.setdefault(path.name, []).append(relative.as_posix())

    def find(text, source):
        # As Quartus does: from the project, from the source's own folder, and
        # then by name alone, for the search paths.
        for base in (PurePosixPath(), PurePosixPath(source).parent):
            try:
                name = safe_relative(base / text)
            except LicenceError:
                continue
            if name in files:
                return [name]
        return by_name.get(PurePosixPath(text).name, []) if PurePosixPath(text).suffix else []

    found = {name: None for name in compiled if not name.lower().endswith(HDL_SUFFIXES)}
    queue, seen = [name for name in reversed(compiled) if name not in found], set()
    while queue:
        source = queue.pop()
        if source in seen or not (tree / source).is_file():
            continue
        seen.add(source)
        pattern = _VHDL_STRING if source.lower().endswith(VHDL_SUFFIXES) else _VERILOG_STRING
        for match in pattern.finditer((tree / source).read_text(errors="replace")):
            text = (match.group("text") or "").strip()
            if not text or "\\" in text:
                continue
            for name in find(text, source):
                if match.group("include") or name.lower().endswith(HDL_SUFFIXES):
                    queue.append(name)
                else:
                    found[name] = found.get(name) or source
    return found


def safe_relative(path):
    parts = []
    for part in PurePosixPath(path).parts:
        if part in ("", "."):
            continue
        if part == ".." and parts:
            # A qip_path join such as rtl/jt12/target/quartus/../../hdl/jt10.v
            # stays inside the repository: resolve it as Quartus does.
            parts.pop()
            continue
        if part == ".." or part.startswith("/") or "\\" in part:
            raise LicenceError(f"compiled path {path} leaves the repository")
        parts.append(part)
    if not parts:
        raise LicenceError("empty compiled path")
    return "/".join(parts)


def detect(text):
    """(licence or None, blocked reason or None) from a file's header."""
    if _BLOCKED_TERMS.search(text):
        return None, "non-commercial or no-redistribution terms"
    spdx = _SPDX.search(text)
    if spdx:
        return spdx_expression(spdx.group(1)), None
    flat = " ".join(text.split()).lower()
    gpl_family = "lesser general public license" if "lesser general public license" in flat else (
        "general public license" if "general public license" in flat else None)
    if gpl_family:
        prefix = "LGPL" if gpl_family.startswith("lesser") else "GPL"
        for version in ("3", "2.1", "2"):
            if prefix == "GPL" and version == "2.1":
                continue
            if re.search(rf"version {re.escape(version)}(?:\.0)?\b", flat):
                later = "any later version" in flat or "or later" in flat
                spdx_version = version if "." in version else version + ".0"
                return f"{prefix}-{spdx_version}-{'or-later' if later else 'only'}", None
        return None, None
    if "permission is hereby granted, free of charge" in flat:
        return "MIT", None
    if re.search(r"redistribution and use in source and (?:binary|synthe[sz]i[sz]ed) forms", flat):
        if "neither the name" in flat or "endorse or promote" in flat:
            return "BSD-3-Clause", None
        return "BSD-2-Clause", None
    if "licensed under the apache license, version 2.0" in flat:
        return "Apache-2.0", None
    if "permission to use, copy, modify, and/or distribute this software" in flat:
        return "ISC", None
    if "released into the public domain" in flat or "placed in the public domain" in flat \
            or "this is free and unencumbered software" in flat:
        return "LicenseRef-public-domain", None
    return None, None


def spdx_expression(raw):
    """A single SPDX id, or ids joined by AND/OR, as written."""
    tokens = raw.replace("(", " ( ").replace(")", " ) ").split()
    for token in tokens:
        if token in ("AND", "OR", "WITH", "(", ")"):
            continue
        if not _SPDX_ID.match(token):
            raise LicenceError(f"unreadable SPDX expression {raw!r}")
    return " ".join(tokens).replace("( ", "(").replace(" )", ")")


def licence_ids(expression):
    return {t for t in expression.replace("(", " ").replace(")", " ").split() if t not in ("AND", "OR", "WITH")}


def copyrights(text):
    lines = []
    for line in text.splitlines():
        match = _COPYRIGHT.match(line)
        if match and len(match.group(1)) <= 200:
            lines.append(match.group(1))
    return lines


def read_header(path):
    with open(path, "rb") as source:
        return source.read(HEADER_BYTES).decode("utf-8", errors="replace")


def port_licence_settings(tree):
    path = Path(tree) / PORT_FILE
    port = tomllib.loads(path.read_text()) if path.is_file() else {}
    licence = port.get("licence", {})
    if set(licence) - {"default", "overrides"}:
        raise LicenceError("fes/port.toml [licence] takes only default and overrides")
    overrides = {}
    for entry in licence.get("overrides", []):
        if set(entry) != {"path", "license", "reason"} or not str(entry["reason"]).strip():
            raise LicenceError("each licence override needs path, license and reason")
        overrides[safe_relative(entry["path"])] = (spdx_expression(entry["license"]), entry["reason"].strip())
    default = licence.get("default")
    return (spdx_expression(default) if default else None), overrides


def scan(tree, project):
    """The licence record for a port's compiled files."""
    tree = Path(tree)
    default, overrides = port_licence_settings(tree)
    root_files = sorted(name for name in ROOT_LICENCE_FILES if (tree / name).is_file())
    files = []
    compiled = compiled_files(tree, project)
    memories = memory_files(tree, compiled)
    for name in compiled:
        path = tree / name
        if not path.is_file():
            raise LicenceError(f"compiled file {name} is missing")
        text = read_header(path)
        licence, blocked = detect(text)
        basis = "header" if licence else None
        if name in overrides:
            licence, basis = overrides[name][0], "override: " + overrides[name][1]
        elif licence is None and blocked is None and default and root_files and name not in memories:
            licence, basis = default, "repository: " + ", ".join(root_files)
        entry = {"path": name, "license": licence, "basis": basis, "copyright": copyrights(text)}
        if blocked:
            entry["blocked"] = blocked
        files.append(entry)
    unused = sorted(set(overrides) - {f["path"] for f in files})
    if unused:
        raise LicenceError("licence overrides name files the project does not compile: " + ", ".join(unused))
    record = {"format": RECORD_FORMAT, "project": project, "root_licence_files": root_files, "files": files}
    record["problems"] = gate(record) + [
        f"{name}: {source} loads it, but the project does not list it; add it to files.qip as MIF_FILE or HEX_FILE "
        "and give it a licence" for name, source in sorted(memories.items()) if name not in compiled]
    record["expression"] = None if record["problems"] else expression(record)
    return record


def gate(record):
    """Why this record may not be published; empty when it may."""
    problems = []
    ids = {SHELL_LICENSE}
    for entry in record["files"]:
        if entry.get("blocked"):
            problems.append(f"{entry['path']}: {entry['blocked']}")
            continue
        if not entry.get("license"):
            problems.append(f"{entry['path']}: no licence" + (
                "" if entry["path"].lower().endswith(HDL_SUFFIXES) else
                " of its own; a memory file needs one, or an override that says where it comes from"))
            continue
        found = licence_ids(entry["license"])
        refused = sorted(found - ALLOWED - {"WITH"})
        if refused:
            problems.append(f"{entry['path']}: licence {', '.join(refused)} is not on the allowed list")
        ids |= found
    if "GPL-2.0-only" in ids and ids & GPL3:
        problems.append("GPL-2.0-only code is mixed with GPL-3.0 code (the port links the GPL-3.0-or-later shell)")
    return problems


def expression(record):
    """The port's SPDX expression: every distinct file licence, ANDed."""
    parts = sorted({entry["license"] for entry in record["files"]})
    return " AND ".join(f"({p})" if " " in p else p for p in parts)


def catalog_license(port_expression):
    """The catalog licence: the port's expression AND the shell's licence."""
    return f"({port_expression}) AND {SHELL_LICENSE}" if " " in port_expression \
        else f"{port_expression} AND {SHELL_LICENSE}"


# The sealed package's [source] notice limit (corepackage.MaxSourceNotice).
MAX_NOTICE = 48 << 10


def notice(record, *, repo, commit, upstream_repo=None):
    """The plain-text notice a sealed port package carries in its [source] table.

    One section per licence (files counted, copyright lines deduplicated in
    first-seen order), then the shell's licence. Licence texts themselves ship
    with the kit software, by SPDX id. Refuses a gated record, and a notice
    over the package limit rather than cutting it short.
    """
    if record.get("problems") or gate(record):
        raise LicenceError("a gated licence record has no notice")
    lines = [f"Source: {repo} at {commit}"]
    if upstream_repo:
        lines.append(f"Ported from: {upstream_repo}")
    sections = {}
    for entry in record["files"]:
        section = sections.setdefault(entry["license"], {"files": 0, "copyright": {}})
        section["files"] += 1
        for line in entry.get("copyright", ()):
            section["copyright"].setdefault(line, None)
    for licence in sorted(sections):
        section = sections[licence]
        lines += ["", f"{licence} ({section['files']} file{'s' if section['files'] != 1 else ''})"]
        lines += ["  " + line for line in section["copyright"]]
    lines += ["", f"FES DE25 MiSTer shell (sys/, derived from Template_MiSTer): {SHELL_LICENSE}"]
    text = "\n".join(lines) + "\n"
    if len(text.encode()) > MAX_NOTICE:
        raise LicenceError(f"licence notice is {len(text.encode())} bytes; the package limit is {MAX_NOTICE}")
    return text


def encode(record):
    return json.dumps(record, indent=2, sort_keys=True) + "\n"


def check(tree, project):
    """Fresh scan equals the committed record and passes the gate."""
    fresh = scan(tree, project)
    committed_path = Path(tree) / RECORD
    if not committed_path.is_file():
        raise LicenceError(f"{RECORD} is missing; run the scan and commit it")
    if committed_path.read_text() != encode(fresh):
        raise LicenceError(f"{RECORD} is stale; rerun the scan and commit it")
    if fresh["problems"]:
        raise LicenceError("licence gate refused: " + "; ".join(fresh["problems"]))
    return fresh


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    parser.add_argument("command", choices=("scan", "check"))
    parser.add_argument("--tree", default=".", help="port fork checkout")
    parser.add_argument("--project", help="Quartus project name (default: fes/port.toml project)")
    args = parser.parse_args(argv)
    project = args.project
    if not project:
        port = tomllib.loads((Path(args.tree) / PORT_FILE).read_text())
        project = port["project"]
    try:
        if args.command == "scan":
            record = scan(args.tree, project)
            (Path(args.tree) / RECORD).write_text(encode(record))
            for problem in record["problems"]:
                print("blocked:", problem, file=sys.stderr)
            print(record["expression"] or "unpublishable")
            return 1 if record["problems"] else 0
        record = check(args.tree, project)
        print(record["expression"])
        return 0
    except LicenceError as error:
        print("port licences:", error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
