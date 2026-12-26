#!/usr/bin/env python3
"""Release the sealed static HDMI+PR shell for cores that build their own persona.

The release holds the shell bundle with only its idle persona, plus what a
persona compile needs: the final static snapshot, the base revision's assembler
baselines and the generated project. build_hdmi_pr_persona_package.py reads it.
It contains vendor IP, so it stays on our build hosts.
"""
from __future__ import annotations

import argparse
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

from boards.de25nano.package.export_core_package import _publish_no_replace, _write_sealed
from boards.de25nano.producers import build_hdmi_pr_persona_package as persona
from boards.de25nano.producers import build_hdmi_pr_shell_package as shell
from scripts.fes_build_common import BuildError
from scripts.quartus_tools import quartus_lease

QUARTUS_NEEDS_VENDOR = 'de25'
ROOT = shell.ROOT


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


def release_shell(root=ROOT, *, quartus_root, vendor_archive, work, output, license_file=None, cache_dir=None) -> Path:
    """Seal the static shell with its idle persona and publish it as a shell release."""
    root = Path(root).resolve()
    output = persona._new_path(output)
    work = persona._new_path(work)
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
        _pack_project(project, stage / persona.PROJECT_TAR)
        cache.restore_blob(static['root_qdb'], stage / persona.ROOT_QDB)
        for field, rel in shell.STATIC_BASE_OUTPUTS:
            cache.restore_blob(static[field], stage / Path(rel).name)
        document = {
            'format': persona.RELEASE_FORMAT,
            'kind': persona.RELEASE_KIND,
            'contract': shell.CONTRACT,
            'shell': persona.shell_binding(manifest),
            'quartus_version': static['quartus_fingerprint']['version'],
            'base_row': static['base_row'],
            'placement': shell.REVIEWED_PLACEMENT,
            'routing': shell.REVIEWED_ROUTING,
            'files': {name: {'size': (stage / name).stat().st_size, 'sha256': shell.sha(stage / name)}
                      for name in persona.RELEASE_FILES},
        }
        document['release_id'] = persona._digest(persona.RELEASE_DOMAIN, document, 'release_id')
        for name in persona.RELEASE_FILES:
            (stage / name).chmod(0o444)
        _write_sealed(stage / 'shell-release.json', persona._json(document))
        _publish_no_replace(stage, output)
    persona.verify_release(output)
    return output


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--root', type=Path, default=ROOT)
    parser.add_argument('--quartus-root', default=os.environ.get('QUARTUS_ROOTDIR', ''))
    parser.add_argument('--license-file', type=Path)
    parser.add_argument('--vendor-archive', type=Path, default=os.environ.get('FES_DE25_VENDOR_ARCHIVE') or None)
    parser.add_argument('--build-cache-dir', type=Path)
    parser.add_argument('--work', type=Path, required=True, help='new directory for the Quartus work')
    parser.add_argument('--output', type=Path, required=True, help='new directory for the release')
    args = parser.parse_args(argv)
    try:
        print(release_shell(args.root, quartus_root=args.quartus_root, vendor_archive=args.vendor_archive,
                            work=args.work, output=args.output, license_file=args.license_file,
                            cache_dir=args.build_cache_dir))
        return 0
    except (OSError, ValueError, KeyError, TypeError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'de25-hdmi-pr-shell-release: {error}\n')


if __name__ == '__main__':
    raise SystemExit(main())
