#!/usr/bin/env python3
"""Build one HDMI+PR persona against a released, sealed DE25 shell.

A core repository compiles its own persona without the other personas and
without the shell's sources, vendor archive or IP generation:

* ``release-shell`` (fes) seals the static shell with only its idle persona and
  writes a shell release: that bundle, the final static snapshot, the base
  revision's assembler baselines and the generated project.
* ``build`` (any fes tree, normally an assembled family tree) compiles one
  persona against a shell release and seals a persona package.
* ``compose`` puts persona packages into the released bundle. The result is an
  ordinary format 2 HDMI+PR shell bundle: kits verify and load it unchanged,
  and the shell producer's --verify, --sign and --pack take it.

A persona package names the exact shell it was compiled against. Composition
refuses it for any other shell.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))

from boards.de25nano.package.export_core_package import (
    HEX40_RE, _publish_no_replace, _snapshot_regular, _write_sealed, build_identity, encode_build_record,
    source_input_closure,
)
from boards.de25nano.producers import build_hdmi_pr_shell_package as shell
from boards.de25nano.producers.hdmi_pr_shell_personas import PERSONAS
from scripts.fes_build_common import BuildError
from scripts.input_identity import with_identities
from scripts.quartus_tools import quartus_lease

ROOT = shell.ROOT
QUARTUS_NEEDS_VENDOR = 'de25'  # release-shell unpacks it; build and compose do not
RECIPE = 'boards/de25nano/producers/build_hdmi_pr_persona_package.py'
ABI = shell.ABI
RELEASE_FORMAT = 1
RELEASE_KIND = 'de25-hdmi-pr-shell-release'
RELEASE_DOMAIN = b'fes-hdmi-pr-shell-release-v1'
PERSONA_FORMAT = 1
PERSONA_KIND = 'de25-hdmi-pr-persona'
PERSONA_DOMAIN = b'fes-hdmi-pr-persona-v1'
ASSEMBLY_RECORD = 'native-core-assembly.json'
PROJECT_TAR = 'project.tar'
ROOT_QDB = 'root_b2.qdb'
MAX_PROJECT_BYTES = 2 * 1024 * 1024 * 1024
RELEASE_FILES = (PROJECT_TAR, ROOT_QDB, *(Path(rel).name for _, rel in shell.STATIC_BASE_OUTPUTS))
RELEASE_KEYS = frozenset({'format', 'kind', 'contract', 'shell', 'quartus_version', 'base_row',
                          'placement', 'routing', 'files', 'release_id'})
PERSONA_KEYS = frozenset({'format', 'kind', 'contract', 'device', 'id', 'core_id', 'hardware_id', 'file', 'size',
                          'sha256', 'build_id', 'source', 'quartus_version', 'shell', 'signoff', 'package_id'})


def _digest(domain: bytes, document: dict, omit: str) -> str:
    body = {key: value for key, value in document.items() if key != omit}
    return hashlib.sha256(domain + b'\0' + shell._canonical_json(body)).hexdigest()


def _json(document: dict) -> bytes:
    return json.dumps(document, indent=2, sort_keys=True).encode('utf-8') + b'\n'


def _load_json(path: Path) -> dict:
    document = json.loads(_snapshot_regular(path, shell.MAX_BUNDLE_FILE_BYTES, path.name))
    if not isinstance(document, dict):
        raise BuildError(f'{path.name} is not a JSON object')
    return document


def _new_path(path) -> Path:
    path = Path(path).absolute()
    if path.is_symlink() or path.exists():
        raise BuildError(f'destination must be a new path: {path}')
    path.parent.mkdir(parents=True, exist_ok=True)
    return path


def _quartus_version(identity: str) -> str:
    return identity.split(' sha256:')[0]


def shell_binding(manifest: dict) -> dict:
    """The identity of the static shell in a verified bundle that a persona is bound to."""
    return {
        'base_sha256': manifest['shell']['sha256'],
        'control_build_id': manifest['control_build_id'],
        'root_qdb_sha256': manifest['root_qdb_sha256'],
        'interface_sha256': manifest['interface_sha256'],
        'clock_reset_sha256': manifest['clock_reset_sha256'],
        'pof0': manifest['pof0'],
    }


# Shell release ---------------------------------------------------------------

def _pack_project(project: Path, destination: Path) -> None:
    """Archive the generated project with fixed owners and times."""
    def normalized(info):
        if not (info.isreg() or info.isdir()):
            raise BuildError('generated shell project holds a link or special file: ' + info.name)
        info.uid = info.gid = 0
        info.uname = info.gname = ''
        info.mtime = 0
        return info
    with tarfile.open(destination, 'x', format=tarfile.PAX_FORMAT) as archive:
        for path in sorted(project.iterdir()):
            archive.add(path, arcname=path.name, filter=normalized)


def verify_release(release: Path) -> tuple[dict, dict]:
    """Check a shell release; return its document and its verified bundle manifest."""
    release = Path(release)
    if release.is_symlink() or not release.is_dir():
        raise BuildError('HDMI+PR shell release must be a regular directory')
    document = _load_json(release / 'shell-release.json')
    if (set(document) != RELEASE_KEYS or document['format'] != RELEASE_FORMAT or document['kind'] != RELEASE_KIND
            or document['contract'] != shell.CONTRACT):
        raise BuildError('HDMI+PR shell release header differs from schema')
    if document['release_id'] != _digest(RELEASE_DOMAIN, document, 'release_id'):
        raise BuildError('HDMI+PR shell release_id mismatch')
    manifest = shell.verify_bundle(release / 'bundle')
    if document['shell'] != shell_binding(manifest):
        raise BuildError('HDMI+PR shell release differs from its sealed bundle')
    if set(document['files']) != set(RELEASE_FILES):
        raise BuildError('HDMI+PR shell release file set differs')
    if {path.name for path in release.iterdir()} != {'bundle', 'shell-release.json', *RELEASE_FILES}:
        raise BuildError('HDMI+PR shell release directory holds other files')
    for name, ref in document['files'].items():
        path = release / name
        if path.is_symlink() or not path.is_file() or path.stat().st_size != ref['size'] or shell.sha(path) != ref['sha256']:
            raise BuildError('HDMI+PR shell release file differs: ' + name)
    if document['files'][ROOT_QDB]['sha256'] != manifest['root_qdb_sha256']:
        raise BuildError('HDMI+PR shell release static snapshot differs from its sealed bundle')
    pof = shell.base_pof_identity(document['base_row'])
    if {'region_id': pof[0], 'hash': pof[1]} != manifest['pof0']:
        raise BuildError('HDMI+PR shell release base evidence differs from its sealed bundle')
    return document, manifest


def release_shell(root=ROOT, *, quartus_root, vendor_archive, work, output, license_file=None, cache_dir=None) -> Path:
    """Seal the static shell with its idle persona and publish it as a shell release."""
    root = Path(root).resolve()
    output = _new_path(output)
    work = _new_path(work)
    work.mkdir()
    bundle = shell.build(root, quartus_root=quartus_root, vendor_archive=vendor_archive, output=work / 'shell',
                         package_output=work / 'bundle', personas=('idle',), license_file=license_file,
                         cache_dir=cache_dir)
    manifest = shell.verify_bundle(bundle)
    summary = json.loads((work / 'shell/build-summary.json').read_text())
    cache = shell.BuildCache(shell.resolve_cache_dir(root, cache_dir))
    static = cache.get_entry('static', summary['cache']['static']['key'])
    if static is None or static['root_qdb']['sha256'] != manifest['root_qdb_sha256']:
        raise BuildError('build cache does not hold the static snapshot that was just sealed')

    paths, _ = shell.common.authenticate_tools(shell.common.scanout(root), quartus_root)
    explore = shell._load_explore(root)
    tools = explore.resolve_quartus(paths['quartus'].parent.parent)
    with tempfile.TemporaryDirectory(prefix='fes-de25-hdmi-pr-home-') as home:
        env = shell.common.execution_environment(Path(home), paths, license_file=license_file)
        with quartus_lease('pro', label='de25 hdmi-pr-shell release'), shell.common.controlled_environment(env):
            project, _ = explore.prepare_minimal_hdmi_pr_project(
                work / 'project', Path(vendor_archive).resolve(), tools,
                ddr_bridge=True, realcore_shell=True, build_id_override=manifest['control_build_id'])
    source = (manifest['build_id'], shell._require_clean_source(root))
    if source != (summary['build_id'], (json.loads((bundle / 'build-inputs.json').read_bytes())['repository'],
                                        summary['revision'])):
        raise BuildError('shell sources changed while the release was built')

    with tempfile.TemporaryDirectory(prefix='.hdmi-pr-release-', dir=output.parent) as temp:
        stage = Path(temp) / 'release'
        stage.mkdir()
        shutil.copytree(bundle, stage / 'bundle')
        _pack_project(project, stage / PROJECT_TAR)
        cache.restore_blob(static['root_qdb'], stage / ROOT_QDB)
        for field, rel in shell.STATIC_BASE_OUTPUTS:
            cache.restore_blob(static[field], stage / Path(rel).name)
        document = {
            'format': RELEASE_FORMAT,
            'kind': RELEASE_KIND,
            'contract': shell.CONTRACT,
            'shell': shell_binding(manifest),
            'quartus_version': static['quartus_fingerprint']['version'],
            'base_row': static['base_row'],
            'placement': shell.REVIEWED_PLACEMENT,
            'routing': shell.REVIEWED_ROUTING,
            'files': {name: {'size': (stage / name).stat().st_size, 'sha256': shell.sha(stage / name)}
                      for name in RELEASE_FILES},
        }
        document['release_id'] = _digest(RELEASE_DOMAIN, document, 'release_id')
        for name in RELEASE_FILES:
            (stage / name).chmod(0o444)
        _write_sealed(stage / 'shell-release.json', _json(document))
        _publish_no_replace(stage, output)
    verify_release(output)
    return output


# Persona package -------------------------------------------------------------

def assembly_source(root: Path) -> dict:
    """The family repository commit behind an assembled tree, or {} for an ordinary checkout."""
    path = Path(root).parents[1] / ASSEMBLY_RECORD
    if not path.is_file():
        return {}
    record = json.loads(path.read_text(encoding='utf-8'))
    source = {'family': record.get('family'), 'family_commit': record.get('commit'), 'fes_ref': record.get('fes_ref')}
    if not all(isinstance(value, str) and value for value in source.values()):
        raise BuildError(ASSEMBLY_RECORD + ' lacks its family, commit or fes_ref')
    return source


def create_persona_record(root: Path, repository: str, revision: str, identities: dict, execution: dict, pid: str,
                          release: dict) -> bytes:
    """Create the build record of one persona compiled against a shell release."""
    root = Path(root).resolve()
    top = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'], cwd=root, text=True).strip())
    roots = sorted({RECIPE, *shell.source_roots_for(root, (pid,))})
    fields = {
        'format': 2,
        'toolchain': 'quartus',
        'repository': repository,
        'revision': revision,
        'source_path': root.relative_to(top).as_posix(),
        'source_roots': roots,
        'source_inputs': source_input_closure(root, roots, policy=shell.common.SOURCE_POLICY),
        'recipe': RECIPE,
        'recipe_sha256': shell.sha(root / RECIPE),
        'abi_definition': ABI,
        'abi_definition_sha256': shell.sha(root / ABI),
        'dependencies': {},
        'tools': dict(identities),
        'parameters': {
            'contract': shell.CONTRACT,
            'device': shell.DEVICE,
            'programming_profile': shell.PROGRAMMING_PROFILE,
            'source_closure_policy': shell.common.SOURCE_POLICY,
            'persona': pid,
            'shell_release_id': release['release_id'],
            'shell_control_build_id': release['shell']['control_build_id'],
            'shell_root_qdb_sha256': release['shell']['root_qdb_sha256'],
            'execution_sha256': shell.common.execution_digest(execution),
        },
    }
    return encode_build_record(with_identities(fields, root=root))


def verify_persona(package: Path) -> dict:
    """Check a persona package offline and return its document."""
    package = Path(package)
    if package.is_symlink() or not package.is_dir():
        raise BuildError('HDMI+PR persona package must be a regular directory')
    document = _load_json(package / 'persona.json')
    if (set(document) - {'capture'} != PERSONA_KEYS or document['format'] != PERSONA_FORMAT
            or document['kind'] != PERSONA_KIND or document['contract'] != shell.CONTRACT
            or document['device'] != shell.DEVICE):
        raise BuildError('HDMI+PR persona package header differs from schema')
    if document['package_id'] != _digest(PERSONA_DOMAIN, document, 'package_id'):
        raise BuildError('HDMI+PR persona package_id mismatch')
    pid = document['id']
    shell.check_persona_spec(pid, document)
    if document['file'] != f'persona_{pid}.rbf':
        raise BuildError('HDMI+PR persona payload name differs')
    if {path.name for path in package.iterdir()} != {'persona.json', 'build-inputs.json', document['file']}:
        raise BuildError('HDMI+PR persona package file set differs')
    record_bytes = _snapshot_regular(package / 'build-inputs.json', shell.MAX_BUNDLE_FILE_BYTES, 'build-inputs.json')
    record = json.loads(record_bytes)
    if build_identity(record_bytes) != document['build_id']:
        raise BuildError('HDMI+PR persona build_id differs from build-inputs.json')
    parameters, source, binding = record['parameters'], document['source'], document['shell']
    if ((record['repository'], record['revision']) != (source.get('repository'), source.get('revision'))
            or parameters.get('persona') != pid
            or parameters.get('shell_control_build_id') != binding['control_build_id']
            or parameters.get('shell_root_qdb_sha256') != binding['root_qdb_sha256']):
        raise BuildError('HDMI+PR persona package differs from build-inputs.json')
    data = _snapshot_regular(package / document['file'], shell.MAX_BUNDLE_FILE_BYTES, document['file'])
    if len(data) != document['size'] or hashlib.sha256(data).hexdigest() != document['sha256']:
        raise BuildError('HDMI+PR persona RBF size or digest differs')
    row = document['signoff']
    slack = row.get('sta_worst_slack')
    if (row.get('status') != 'pass' or type(row.get('sta_rows')) is not int or row['sta_rows'] <= 0
            or row.get('sta_negative_rows') != 0 or type(slack) not in (int, float) or not slack >= 0
            or row.get('root_partition_reused') is not True or row.get('integrity') != 'OK'
            or row.get('pof0') != binding['pof0']):
        raise BuildError('HDMI+PR persona package lacks qualified timing sign-off')
    return document


def _extract_project(archive: Path, project: Path) -> None:
    project.mkdir(parents=True)
    with tarfile.open(archive, 'r:') as tar:
        total = 0
        for member in tar:
            total += member.size
            if not (member.isreg() or member.isdir()) or total > MAX_PROJECT_BYTES:
                raise BuildError('HDMI+PR shell release project is not a plain file tree')
            tar.extract(member, project, filter='data')


def build_persona(root=ROOT, *, quartus_root, release, persona, work, package_output, license_file=None,
                  toolchain_cache_root=None) -> Path:
    """Compile one persona of this tree against a shell release and seal its package."""
    root, release = Path(root).resolve(), Path(release).resolve()
    if persona not in PERSONAS or persona == 'idle':
        raise BuildError(f'this tree defines no HDMI+PR persona {persona!r}')
    spec = PERSONAS[persona]
    rev = spec['revision']
    checked = shell.check_persona_spec(persona, spec)
    if rev != shell.persona_revision(persona):
        raise BuildError(f'HDMI+PR persona {persona} must use revision {shell.persona_revision(persona)}')
    package_output, work = _new_path(package_output), _new_path(work)
    if persona in shell.TOOLCHAIN_CACHE_PERSONAS and not (
            toolchain_cache_root and Path(toolchain_cache_root).expanduser().is_dir()):
        raise BuildError(f'{persona} persona requires --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT')
    document, manifest = verify_release(release)
    source = shell.require_clean_source(root, pinned_inputs=(RECIPE, ABI))
    builder = shell.common.scanout(root)
    paths, identities = shell.common.authenticate_tools(builder, quartus_root)
    if _quartus_version(identities['quartus']) != document['quartus_version']:
        raise BuildError(f'shell release needs Quartus {document["quartus_version"]!r}')
    explore = shell._load_explore(root)
    tools = explore.resolve_quartus(paths['quartus'].parent.parent)
    base_pof = (manifest['pof0']['region_id'], manifest['pof0']['hash'])

    with tempfile.TemporaryDirectory(prefix='fes-de25-hdmi-pr-home-') as home:
        env = shell.common.execution_environment(Path(home), paths, license_file=license_file)
        execution = shell.common.execution_inputs(paths, env)
        record = create_persona_record(root, *source, identities, execution, persona, document)
        work.mkdir()
        project = work / 'project'
        _extract_project(release / PROJECT_TAR, project)
        shutil.copyfile(release / ROOT_QDB, project / ROOT_QDB)
        (project / 'output_files').mkdir(exist_ok=True)
        for _, rel in shell.STATIC_BASE_OUTPUTS:
            shutil.copyfile(release / Path(rel).name, project / rel)
        run_env = dict(env)
        if persona in shell.TOOLCHAIN_CACHE_PERSONAS:
            run_env['FES_TOOLCHAIN_CACHE_ROOT'] = str(Path(toolchain_cache_root).expanduser().resolve())
        with quartus_lease('pro', label=f'de25 hdmi-pr persona {persona}'), shell.common.controlled_environment(run_env):
            extra = getattr(explore, f'stage_{persona}_sources')(project, work)
            shell.write_revisions(explore, project, {persona: spec}, {persona: extra},
                                  placement=document['placement'], routing=document['routing'])
            row = explore.compile_and_analyze_rev(
                tools, project, work, rev, is_base=False, base_pof=document['base_row']['pfg']['sof'],
                log_prefix='hdmi-pr-persona')
        (work / 'compile-row.json').write_bytes(_json(row))
        signoff = shell.signoff_row(rev, row, base_pof)
        for name, rel in ((ROOT_QDB, ROOT_QDB), *((Path(rel).name, rel) for _, rel in shell.STATIC_BASE_OUTPUTS)):
            if shell.sha(project / rel) != document['files'][name]['sha256']:
                raise BuildError(f'{rel} changed while the persona compiled against it')
        if (shell.require_clean_source(root, pinned_inputs=(RECIPE, ABI)) != source
                or shell.common.authenticate_tools(builder, quartus_root) != (paths, identities)
                or shell.common.execution_inputs(paths, env) != execution
                or create_persona_record(root, *source, identities, execution, persona, document) != record):
            raise BuildError('HDMI+PR persona source/tool/execution inputs changed during build')

        data = _snapshot_regular(project / 'output_files' / f'{rev}.slot0.rbf', shell.MAX_BUNDLE_FILE_BYTES, rev)
        package = {
            'format': PERSONA_FORMAT,
            'kind': PERSONA_KIND,
            'contract': shell.CONTRACT,
            'device': shell.DEVICE,
            'id': persona,
            **checked,
            'file': f'persona_{persona}.rbf',
            'size': len(data),
            'sha256': hashlib.sha256(data).hexdigest(),
            'build_id': build_identity(record),
            'source': {'repository': source[0], 'revision': source[1], **assembly_source(root)},
            'quartus_version': document['quartus_version'],
            'shell': document['shell'],
            'signoff': signoff,
        }
        package['package_id'] = _digest(PERSONA_DOMAIN, package, 'package_id')
        with tempfile.TemporaryDirectory(prefix='.hdmi-pr-persona-', dir=package_output.parent) as temp:
            stage = Path(temp) / 'package'
            stage.mkdir()
            _write_sealed(stage / package['file'], data)
            _write_sealed(stage / 'build-inputs.json', record)
            _write_sealed(stage / 'persona.json', _json(package))
            _publish_no_replace(stage, package_output)
    verify_persona(package_output)
    return package_output


# Composition -----------------------------------------------------------------

def compose(bundle: Path, packages, output: Path) -> Path:
    """Seal a shell bundle's own personas and separately built persona packages into one bundle."""
    bundle, output = Path(bundle), _new_path(output)
    base = shell.verify_bundle(bundle)
    record = _load_json(bundle / 'build-inputs.json')
    signoff = _load_json(bundle / 'timing-signoff.json')
    if shell.composed_packages(record):
        raise BuildError('compose starts from a shell bundle without composed personas')
    if not packages:
        raise BuildError('compose needs at least one persona package')
    files = {entry['file']: _snapshot_regular(bundle / entry['file'], shell.MAX_BUNDLE_FILE_BYTES, entry['file'])
             for entry in (base['shell'], *base['personas'])}
    entries = {entry['id']: entry for entry in base['personas']}
    package_ids, sources = {}, {}
    for path in packages:
        document = verify_persona(path)
        pid = document['id']
        if document['shell'] != shell_binding(base):
            raise BuildError(f'persona {pid} was compiled against another static shell')
        if pid in entries:
            raise BuildError(f'bundle already has a persona {pid}')
        if document['hardware_id'] in {entry['hardware_id'] for entry in entries.values()}:
            raise BuildError(f'persona {pid} reuses hardware_id {document["hardware_id"]:#010x}')
        if HEX40_RE.fullmatch(document['source']['revision']) is None:
            raise BuildError(f'persona {pid} has no source revision')
        data = _snapshot_regular(Path(path) / document['file'], shell.MAX_BUNDLE_FILE_BYTES, document['file'])
        if hashlib.sha256(data).hexdigest() != document['sha256']:
            raise BuildError(f'persona {pid} changed while it was composed')
        entry = shell.persona_entry(pid, document, data, shell_sha=base['shell']['sha256'],
                                    control_build_id=base['control_build_id'],
                                    root_qdb_sha256=base['root_qdb_sha256'], pof0=base['pof0'])
        entry['package_id'] = package_ids[pid] = document['package_id']
        sources[f'hdmi-pr-personas/{pid}'] = document['source']['revision']
        entries[pid] = entry
        files[document['file']] = data
        signoff['revisions'][shell.persona_revision(pid)] = document['signoff']
    ordered = sorted(entries.values(), key=lambda entry: entry['hardware_id'])

    # The record stays the shell's own build record. Each composed persona is a
    # dependency, named by its source revision and by the digest of its package.
    record.pop('identities')
    record['dependencies'] = dict(sorted(sources.items()))
    record['parameters'].update({
        'personas': ','.join(entry['id'] for entry in ordered),
        shell.PERSONA_PACKAGES: ','.join(f'{pid}={package_ids[pid]}' for pid in sorted(package_ids)),
    })
    record_bytes = encode_build_record(with_identities(record))
    manifest = {key: value for key, value in base.items() if key != 'package_id'}
    manifest.update(build_id=build_identity(record_bytes), personas=ordered)
    return shell.publish_bundle(output, manifest, record_bytes=record_bytes, signoff=signoff, files=files)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest='command', required=True)
    quartus = argparse.ArgumentParser(add_help=False)
    quartus.add_argument('--root', type=Path, default=ROOT)
    quartus.add_argument('--quartus-root', default=os.environ.get('QUARTUS_ROOTDIR', ''))
    quartus.add_argument('--license-file', type=Path)
    quartus.add_argument('--work', type=Path, required=True, help='new directory for the Quartus work')
    release = sub.add_parser('release-shell', parents=[quartus], help='seal the static shell for persona builds')
    release.add_argument('--vendor-archive', type=Path, default=os.environ.get('FES_DE25_VENDOR_ARCHIVE') or None)
    release.add_argument('--build-cache-dir', type=Path)
    release.add_argument('--output', type=Path, required=True)
    build = sub.add_parser('build', parents=[quartus], help='compile one persona against a shell release')
    build.add_argument('--shell-release', type=Path, required=True)
    build.add_argument('--persona', required=True)
    build.add_argument('--toolchain-cache-root', type=Path, default=os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or None)
    build.add_argument('--package-output', type=Path, required=True)
    join = sub.add_parser('compose', help='put persona packages into a sealed shell bundle')
    join.add_argument('--bundle', type=Path, required=True, help="a shell release's bundle directory")
    join.add_argument('--output', type=Path, required=True)
    join.add_argument('packages', type=Path, nargs='+')
    check = sub.add_parser('verify', help='check a shell release or a persona package')
    check.add_argument('path', type=Path)
    args = parser.parse_args(argv)
    try:
        if args.command == 'release-shell':
            print(release_shell(args.root, quartus_root=args.quartus_root, vendor_archive=args.vendor_archive,
                                work=args.work, output=args.output, license_file=args.license_file,
                                cache_dir=args.build_cache_dir))
        elif args.command == 'build':
            print(build_persona(args.root, quartus_root=args.quartus_root, release=args.shell_release,
                                persona=args.persona, work=args.work, package_output=args.package_output,
                                license_file=args.license_file, toolchain_cache_root=args.toolchain_cache_root))
        elif args.command == 'compose':
            print(compose(args.bundle, args.packages, args.output))
        else:
            is_release = (args.path / 'shell-release.json').is_file()
            document = verify_release(args.path)[0] if is_release else verify_persona(args.path)
            print(json.dumps({key: document[key] for key in ('kind', 'shell')} | {
                'id': document['release_id' if is_release else 'package_id']}, indent=2, sort_keys=True))
        return 0
    except (OSError, ValueError, KeyError, TypeError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'de25-hdmi-pr-persona: {error}\n')


if __name__ == '__main__':
    raise SystemExit(main())
