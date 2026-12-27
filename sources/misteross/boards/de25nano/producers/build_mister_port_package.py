#!/usr/bin/env python3
"""Build a MiSTer port for the DE25 against the FES MiSTer shell (ADR 0011).

One producer serves every port. Its recipe comes from the port's row in
config/cores.toml and carries the fork and pinned commit as producer options,
so a moved pin is a new recipe and a new build. This module:

1. fetches the fork into the shared cache and checks the pin is on its `fes`
   branch (scripts/mister_port.py);
2. exports its project at that commit without upstream sys/, reads fes/port.toml and
   refuses a port whose committed fes/licenses.json is stale or fails the
   licence gate (scripts/port_licenses.py);
3. hands the tree to the DE25 MiSTer shell
   (boards/de25nano/mister_shell/build.py), which owns synthesis, the full
   timing and input-review gates, the build record and the package.

The record names the port's provenance (fork, commit, upstream, upstream
commit and licence expression) beside the shell's own parameters, so the
sealed package says which source built it. Nothing is programmed.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from dataclasses import dataclass
import argparse
import hashlib
import importlib
import json
import os
from pathlib import Path
import sys
import tempfile

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from scripts import mister_port, port_licenses
from scripts.fes_build_common import BuildError, _require_clean_source as require_clean_source
from boards.de25nano.producers.build_menu_package import execution_environment, execution_inputs  # noqa: F401

ROOT = Path(__file__).resolve().parents[3]
RECIPE = 'boards/de25nano/producers/build_mister_port_package.py'
SHELL_MODULE = 'boards.de25nano.mister_shell.build'
CACHE_ENVIRONMENT = 'FES_CACHE_ROOT'


@dataclass(frozen=True)
class PortSource:
    """A port's pinned source, exported and checked, as the shell builds it."""
    tree: Path
    core_id: str
    project: str
    repo: str
    commit: str
    upstream_repo: str
    upstream_commit: str
    license_expression: str
    licenses_sha256: str
    metadata: dict
    licence_record: dict

    def provenance(self):
        """What a build record and the sealed package say about the port's source."""
        return {'repo': self.repo, 'commit': self.commit, 'upstream_repo': self.upstream_repo,
                'upstream_commit': self.upstream_commit, 'license': self.license_expression,
                'licenses_sha256': self.licenses_sha256}

    def manifest_fields(self):
        """The sealed manifest's name, version and description for this port.

        fes/port.toml `version` is its schema version, not the core's: the
        core's version is `version_label`, else a SemVer prerelease naming the
        pinned fork commit (0.0.0-g<commit>), as the sealed manifest requires.
        """
        label = self.metadata['label']
        return {'name': self.metadata.get('name') or label,
                'version': self.metadata.get('version_label') or '0.0.0-g' + self.commit[:12],
                'description': self.metadata.get('description') or label}

    def manifest_source(self):
        """The sealed manifest's [source] table: catalog licence, provenance and notice."""
        try:
            text = port_licenses.notice(self.licence_record, repo=self.repo, commit=self.commit,
                                        upstream_repo=self.upstream_repo)
        except port_licenses.LicenceError as error:
            raise BuildError(f'{self.repo}@{self.commit}: {error}') from error
        return {'license': port_licenses.catalog_license(self.license_expression), 'repository': self.repo,
                'revision': self.commit, 'upstream_repository': self.upstream_repo,
                'upstream_revision': self.upstream_commit, 'notice': text}


def shell():
    """The DE25 MiSTer shell's build module, which owns compilation and packaging."""
    try:
        return importlib.import_module(SHELL_MODULE)
    except ModuleNotFoundError as error:
        if error.name and SHELL_MODULE.startswith(error.name):
            raise BuildError('the DE25 MiSTer shell is not in this source tree yet') from error
        raise


def port_cache(cache_root=None):
    if cache_root is not None:
        return Path(cache_root)
    configured = os.environ.get(CACHE_ENVIRONMENT)
    if not configured or not Path(configured).is_absolute():
        raise BuildError('a port build needs an absolute ' + CACHE_ENVIRONMENT + ' or --cache-root for its fork cache')
    return Path(configured) / 'misteross-toolchains'


def prepare(port_core_id, port_repo, port_commit, workdir, *, cache_root=None):
    """Fetch, export and check one port at its pin."""
    try:
        bare = mister_port.fetch(port_repo, port_commit, port_cache(cache_root))
        project = mister_port.project_tree(bare, port_commit, port_core_id)
        metadata = mister_port.parse_metadata(mister_port.read_file(bare, project, mister_port.PORT_FILE),
                                              core_id=port_core_id)
        upstream = mister_port.upstream_commit(bare, port_commit, metadata.get('mirror_branch', 'master'))
        tree = mister_port.export(bare, project, Path(workdir) / 'port')
        record = port_licenses.check(tree, metadata['project'])
    except (mister_port.PortError, port_licenses.LicenceError) as error:
        raise BuildError(f'{port_repo}@{port_commit}: {error}') from error
    licences = (tree / port_licenses.RECORD).read_bytes()
    return PortSource(tree=tree, core_id=metadata['core_id'], project=metadata['project'], repo=port_repo,
                      commit=port_commit, upstream_repo=metadata['upstream_repo'], upstream_commit=upstream,
                      license_expression=record['expression'],
                      licenses_sha256=hashlib.sha256(licences).hexdigest(), metadata=metadata,
                      licence_record=record)


def check(source):
    """Refuse a port the shell would refuse, or whose reviewed tables do not parse or fit it."""
    problems = shell().check_port(source.tree)
    if not problems:
        problems += shell().check_reviewed(source.tree, source.core_id)
    from boards.de25nano.scanout import machine_findings
    try:
        table = machine_findings.port_table_bytes(source.tree)
        if table is not None:
            machine_findings.port_bases(source.core_id, table)
    except BuildError as error:
        problems.append(str(error))
    if problems:
        raise BuildError(f'{source.repo}@{source.commit}: ' + '; '.join(problems))


def _require_clean_source(root, *, identity_version=2, port_core_id=None, port_repo=None, port_commit=None):
    if not port_core_id or not mister_port.CORE_ID.match(port_core_id):
        raise BuildError('a port build names its mister.<name> core id')
    if not port_repo or not port_commit:
        raise BuildError('a port build names its fork and pinned commit')
    mister_port.fork_name(port_repo)
    if not mister_port.COMMIT.match(port_commit):
        raise BuildError('port_commit must be a 40-hex commit id')
    return require_clean_source(Path(root), identity_version=identity_version, pinned_inputs=(RECIPE,))


_CACHE_ROOT = None


def _authenticate_tools(root, *, cache_root=None, gpu_router=None):
    global _CACHE_ROOT
    _CACHE_ROOT = cache_root
    return shell().authenticate(root, cache_root=cache_root)


def create_build_record(root, repository, revision, identities, execution, captured=None, *,
                        port_core_id, port_repo, port_commit, identity_version=2, cache_root=None):
    """The shell's build record for this port, with the port's provenance in it."""
    with tempfile.TemporaryDirectory(prefix='fes-mister-port-') as workdir:
        source = prepare(port_core_id, port_repo, port_commit, workdir,
                         cache_root=_CACHE_ROOT if cache_root is None else cache_root)
        record = shell().create_build_record(root, repository, revision, identities, execution, captured,
                                             port=source, identity_version=identity_version)
    parameters = json.loads(record).get('parameters', {})
    if any(parameters.get('port_' + field) != value for field, value in source.provenance().items()):
        raise BuildError('the shell build record does not carry this port\'s provenance')
    return record


def build(root=ROOT, *, port_core_id, port_repo, port_commit, cache_root=None, **options):
    """Fetch and check the port, then let the shell build and package it."""
    root = Path(root).resolve()
    repository, revision = _require_clean_source(root, port_core_id=port_core_id, port_repo=port_repo,
                                                 port_commit=port_commit)
    with tempfile.TemporaryDirectory(prefix='fes-mister-port-') as workdir:
        source = prepare(port_core_id, port_repo, port_commit, workdir, cache_root=cache_root)
        return shell().build_port(source.tree, core_id=source.core_id, port=source, root=root,
                                  repository=repository, revision=revision, cache_root=cache_root, **options)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split('\n', 1)[0])
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--port-core-id', required=True)
    parser.add_argument('--port-repo', required=True)
    parser.add_argument('--port-commit', required=True)
    parser.add_argument('--cache-root', type=Path)
    parser.add_argument('--check-only', action='store_true',
                        help='fetch, export, run the licence gate and the shell\'s port check; build nothing')
    args, rest = parser.parse_known_args(argv)
    if args.check_only:
        with tempfile.TemporaryDirectory(prefix='fes-mister-port-') as workdir:
            source = prepare(args.port_core_id, args.port_repo, args.port_commit, workdir,
                             cache_root=args.cache_root)
            check(source)
            print(json.dumps({'core_id': source.core_id, **source.provenance()}, indent=2, sort_keys=True))
        return
    shell().main(rest, port_build=lambda **options: build(args.root, port_core_id=args.port_core_id,
                                                          port_repo=args.port_repo,
                                                          port_commit=args.port_commit,
                                                          cache_root=args.cache_root, **options))


if __name__ == '__main__':
    try:
        main()
    except BuildError as error:
        print(f'mister port: {error}', file=sys.stderr)
        sys.exit(1)
