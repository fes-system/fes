#!/usr/bin/env python3
"""Scaffold a MiSTer port's fork for FES (ADR 0011): `make port-init`.

Run in a checkout of the fork's `fes` branch. It writes:

* fes/port.toml, seeded from the core's CONF_STR (name, media extensions)
  with the fields the porter fills marked TODO;
* fes/licenses.json, the first licence scan (scripts/port_licenses.py);
* fes/README.md, where the porter records what changed from upstream;
* .github/workflows/fes-port-ci.yml, fes-port-sync.yml and fes-port-pin.yml,
  callers of the reusable port CI, upstream sync and pin workflows in
  fes-system/fes;
* AGENTS.md and CLAUDE.md, how PRs in the fork are reviewed and merged.

Existing files are never overwritten. The porter then fills every "todo"
(system, family_id) and checks label, core_class, presentation and credits,
reruns the licence scan, and commits.
"""
import argparse
from pathlib import Path
import re
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts import mister_port, port_licenses  # noqa: E402

DEFAULT_WORKFLOW_REF = "port-workflows-v9"
_CONF_STR = re.compile(r"\bCONF_STR\s*=\s*\{(.*?)\}\s*;", re.S)
_STRING = re.compile(r'"((?:[^"\\]|\\.)*)"')
_PREFIX = re.compile(r"^(?:[HhDd][0-9A-Za-z]|P[0-9]+)+")


def conf_str(text):
    """The CONF_STR entries of an emu top, in order."""
    match = _CONF_STR.search(text)
    if not match:
        return []
    joined = "".join(_STRING.findall(match.group(1)))
    return [entry for entry in joined.split(";") if entry]


def media_extensions(entries):
    """Extensions a launch can load: the first always-visible file-load entry's (F or FS) and every
    such drive's (S). Lower case with dots, each once."""
    found, files = [], False
    for entry in entries[1:]:
        if re.match(r"^[Hh]", entry):
            continue
        body = _PREFIX.sub("", entry)
        match = re.match(r"^(FS?|SC?)[0-9]?,([A-Za-z0-9 ]+)(?:,|$)", body)
        if not match or len(match.group(2)) % 3 or (files and body[0] == "F"):
            continue
        files = files or body[0] == "F"
        ext = match.group(2)
        found += ["." + ext[i:i + 3].strip().lower() for i in range(0, len(ext), 3) if ext[i:i + 3].strip()]
    return list(dict.fromkeys(found))


def project_name(tree, project=None):
    """The Quartus project whose emu top is <project>.sv (MiSTer repos also carry *_Q13.qpf variants)."""
    if project:
        return project
    projects = sorted(p.stem for p in Path(tree).glob("*.qpf") if (Path(tree) / (p.stem + ".sv")).is_file())
    if len(projects) != 1:
        raise SystemExit(f"expected one Quartus project with a matching .sv top in {tree}, found {projects or 'none'};"
                         " name it with --project")
    return projects[0]


def toml_string(value):
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def port_toml(core_id, project, upstream_repo, name, extensions, default_licence):
    exts = ", ".join(toml_string(e) for e in extensions)
    licence = (f"default = {toml_string(default_licence)}  # applies only to files without a header\n"
               if default_licence else "# default = \"GPL-3.0-or-later\"  # only if upstream has a root licence file\n")
    return f"""# FES port metadata (ADR 0011). Read by the FES farm at the commit pinned in
# fes-system/fes config/cores.toml. Fill every "todo", then rerun the licence scan.
version = 1
core_id = {toml_string(core_id)}
project = {toml_string(project)}
system = "todo"            # FES system id, shared with native cores of the same machine
family_id = "todo"
label = {toml_string(name or "todo")}
description = ""
core_class = "console"     # computer | console | handheld | arcade | utility
standing = "experimental"
upstream_repo = {toml_string(upstream_repo)}
mirror_branch = "master"
credits = []               # upstream authors, one short line each
interfaces = [{{ id = "{mister_port.SHELL_INTERFACE}", major = 1, minor = 0 }}]
# A core used with a keyboard also lists {{ id = "fes.keyboard.hid", major = 1, minor = 0 }}.

[media_profile]
extensions = [{exts}]
requires_media = true
supports_saves = false

[presentation]
family_label = {toml_string(name or "todo")}

[licence]
{licence}"""


def ci_workflow(ref):
    return f"""# FES port CI: licence gate and port metadata (fes-system/fes ADR 0011).
name: FES port CI
on:
  pull_request:
  push:
    branches: [fes]
jobs:
  port:
    uses: fes-system/fes/.github/workflows/port-ci.yml@{ref}
    with:
      fes_ref: {ref}
"""


def sync_workflow(ref, upstream_repo, mirror_branch):
    return f"""# Weekly upstream sync: fast-forward the {mirror_branch} mirror, then open a
# merge PR into fes (fes-system/fes ADR 0011 D5).
name: FES upstream sync
on:
  schedule:
    - cron: "17 3 * * 1"
  workflow_dispatch:
permissions:
  contents: write
  pull-requests: write
jobs:
  sync:
    uses: fes-system/fes/.github/workflows/port-sync.yml@{ref}
    with:
      upstream_repo: {upstream_repo}
      mirror_branch: {mirror_branch}
    secrets: inherit
"""


def pin_workflow(ref):
    return f"""# Opens the pin PR in fes-system/fes when fes moves (fes-system/fes ADR 0011).
name: FES port pin
on:
  push:
    branches: [fes]
jobs:
  pin:
    uses: fes-system/fes/.github/workflows/port-pin.yml@{ref}
    secrets: inherit
"""


README = """# FES port

This fork builds {name} for the FES DE25 against the FES MiSTer shell
(fes-system/fes ADR 0011). Upstream: {upstream}. The `{mirror}` branch mirrors
upstream; port work is on `fes`. Port files live under `fes/`; every edit to
an upstream file is marked `FES:` with its reason. The short version for
readers is at the top of the fork's own README.

## Changes from upstream

- (none yet)
"""


AGENTS = """# Working in this fork

This is a MiSTer core's fork for FES. The shared rulebook is
[AGENTS.md in fes-system/fes](https://github.com/fes-system/fes/blob/main/AGENTS.md#pr-workflow-lanes-merge-gate-review-stacks-hil-ops):
lanes, merge gate, review, stacks and merge authority. It applies here, with
the differences below. How a port is built and pinned:
[MiSTer ports](https://github.com/fes-system/fes/blob/main/docs/mister-ports.md).

A PR that changes how the port differs from upstream updates `fes/README.md`
and the section at the top of the fork's own README.

## Branches

- PRs go into `fes`. `{mirror}` is a pure mirror of upstream: never commit to it
  or open a PR into it.
- Never force-push or rebase `fes`: published pins name its commits.

## Handing a PR to Lander

Finish the `@codex review` cycle, mark the PR ready, add `lane:lander`, and
comment what was tested and what is left. `lane:deano` keeps Lander off a PR.

## Merge gate here

- **CI:** `FES port CI` is green on the exact head. It checks `fes/port.toml`,
  the licence record and the shell's port check. It runs no Quartus.
- **Trial build:** a PR that changes what is compiled (RTL, `.qip`, `.sdc`,
  `fes/signoff.toml`, `fes/sdram.toml`, `fes/ddram.toml`) links a DE25 build of
  its head that passes timing and signoff. Never relax a timing, signoff or
  licence check to pass.
- **HIL:** not owed on the fork PR. It is owed at the pin, where the nightly
  runs the core on a kit. If the PR already has a kit result, it links it.
- **Merge method:** squash, except an upstream sync PR (head `{mirror}`), which
  takes a merge commit (`gh pr merge N --merge --match-head-commit <sha>`).
  Pins need the merge base with `{mirror}`.
- **A PR that changes no built file** (this file, READMEs) merges with
  `[skip ci]` in the merge commit's subject (`--subject "... [skip ci]"`), so
  it opens no pin PR and causes no rebuild.

## After the merge

A push to `fes` opens the PR that moves this port's pin, if the port is pinned.
That PR is reviewed on its own. Merging here publishes nothing. Showing a
held-back port to users, and promoting it to stable, need Deano's OK.
"""


def write_new(path, text, written):
    path = Path(path)
    if path.exists():
        print(f"kept existing {path}")
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    written.append(str(path))


def init(tree, core_id, upstream_repo, *, default_licence=None, ref=DEFAULT_WORKFLOW_REF, mirror_branch="master",
         project=None):
    tree = Path(tree)
    if not mister_port.CORE_ID.match(core_id):
        raise SystemExit("core id must be mister.<name>")
    if not mister_port.UPSTREAM_REPO.match(upstream_repo):
        raise SystemExit("upstream repo must be https://github.com/<owner>/<repo>")
    project = project_name(tree, project)
    top = tree / f"{project}.sv"
    entries = conf_str(top.read_text(errors="replace")) if top.is_file() else []
    name = entries[0].split(";")[0] if entries else ""
    written = []
    write_new(tree / mister_port.PORT_FILE,
              port_toml(core_id, project, upstream_repo, name, media_extensions(entries), default_licence), written)
    write_new(tree / "fes/README.md", README.format(name=name or project, upstream=upstream_repo,
                                                     mirror=mirror_branch), written)
    write_new(tree / "AGENTS.md", AGENTS.format(mirror=mirror_branch), written)
    write_new(tree / "CLAUDE.md", "@AGENTS.md\n", written)
    write_new(tree / ".github/workflows/fes-port-ci.yml", ci_workflow(ref), written)
    write_new(tree / ".github/workflows/fes-port-sync.yml", sync_workflow(ref, upstream_repo, mirror_branch), written)
    write_new(tree / ".github/workflows/fes-port-pin.yml", pin_workflow(ref), written)
    record = port_licenses.scan(tree, project)
    (tree / port_licenses.RECORD).write_text(port_licenses.encode(record))
    written.append(str(tree / port_licenses.RECORD))
    return written, record


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    parser.add_argument("--tree", default=".", help="checkout of the fork's fes branch")
    parser.add_argument("--core-id", required=True, help="mister.<name>")
    parser.add_argument("--upstream", required=True, help="https://github.com/<owner>/<repo> the fork follows")
    parser.add_argument("--default-licence", help="SPDX id for header-less files, if upstream has a root licence")
    parser.add_argument("--project", help="Quartus project name, when the tree has several")
    parser.add_argument("--workflow-ref", default=DEFAULT_WORKFLOW_REF,
                        help="fes-system/fes tag the fork's workflows call")
    args = parser.parse_args(argv)
    written, record = init(args.tree, args.core_id, args.upstream, default_licence=args.default_licence,
                           ref=args.workflow_ref, project=args.project)
    for path in written:
        print("wrote", path)
    for problem in record["problems"]:
        print("licence:", problem)
    print("licence expression:", record["expression"] or "not publishable yet")


if __name__ == "__main__":
    main()
