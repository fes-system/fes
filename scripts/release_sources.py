#!/usr/bin/env python3
"""Verify, stage, and check published OS corresponding-source release assets (#79, #80).

Keeps every sealed release bundle untouched: source archives live beside the
sealed release directory (linux-sources.tar for DE10, fes-de25-sources.tar for
DE25). Release assets are keyed by board and exact rootfs SHA-256 and hosted
under the public fes-system/fes GitHub repository.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import appliance, de25_sources_archive

PUBLIC_REPO = 'fes-system/fes'
RELEASE_DOWNLOAD_BASE = f'https://github.com/{PUBLIC_REPO}/releases/download'
DE10_TOP = 'fes-linux-sources'
HEX64_RE = re.compile(r'[0-9a-f]{64}')
TAG_RE = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}')
METADATA_FORMAT = 1


def digest(path: Path) -> str:
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def _validate_repo(repo: str) -> str:
    if repo != PUBLIC_REPO:
        raise ValueError(f'source archive release assets must use public repository {PUBLIC_REPO}, got {repo!r}')
    return repo


def _validate_tag(tag: str) -> str:
    if not isinstance(tag, str) or TAG_RE.fullmatch(tag) is None:
        raise ValueError(f'invalid release tag: {tag!r}')
    return tag


def asset_name(board: str, rootfs_sha256: str) -> str:
    appliance.selected_board(board)
    if not isinstance(rootfs_sha256, str) or HEX64_RE.fullmatch(rootfs_sha256) is None:
        raise ValueError('rootfs SHA-256 must be 64 lowercase hex characters')
    return f'linux-sources-{board}-{rootfs_sha256}.tar'


def public_asset_url(tag: str, name: str, repo: str = PUBLIC_REPO) -> str:
    _validate_repo(repo)
    _validate_tag(tag)
    if not name or '/' in name or '\\' in name or '..' in name:
        raise ValueError(f'invalid release asset name: {name!r}')
    return f'{RELEASE_DOWNLOAD_BASE}/{tag}/{name}'


def _default_archive_name(board: str) -> str:
    appliance.selected_board(board)
    return appliance.SOURCES_NAME if board == appliance.BOARD else appliance.DE25_SOURCES_NAME


def verify_de10_archive(archive: Path, *, expected_sha256: str | None = None) -> dict:
    """Verify a packed DE10 linux-sources.tar offline."""
    archive = appliance.regular(archive)
    actual_sha = digest(archive)
    if expected_sha256 is not None:
        if HEX64_RE.fullmatch(expected_sha256) is None or actual_sha != expected_sha256:
            raise ValueError(f'DE10 source archive SHA-256 differs from expected: {actual_sha}')
    prefix = DE10_TOP + '/'
    names = {}
    with tarfile.open(archive, 'r:*') as opened:
        for member in opened.getmembers():
            if not member.isfile():
                raise ValueError(f'source archive member is not a regular file: {member.name}')
            if (member.name.startswith('/') or '..' in Path(member.name).parts
                    or not member.name.startswith(prefix)):
                raise ValueError(f'source archive member escapes {DE10_TOP}: {member.name}')
            if member.uid != 0 or member.gid != 0 or member.uname != '' or member.gname != '':
                raise ValueError(f'source archive member has non-deterministic ownership: {member.name}')
            if member.name in names:
                raise ValueError(f'source archive has duplicate member: {member.name}')
            names[member.name] = member
        for required in (f'{prefix}SOURCE.md', f'{prefix}legal-info/manifest.csv'):
            if required not in names:
                raise ValueError(f'DE10 source archive lacks: {required}')
        if not any(name.startswith(f'{prefix}fes-window/') for name in names):
            raise ValueError('DE10 source archive lacks fes-window module sources')
        source_md = opened.extractfile(names[f'{prefix}SOURCE.md']).read().decode('utf-8')
        if 'github.com/DeanoC/fes' in source_md:
            raise ValueError('DE10 SOURCE.md references retired github.com/DeanoC/fes URL')
        if f'https://github.com/{PUBLIC_REPO}' not in source_md:
            raise ValueError(f'DE10 SOURCE.md does not reference https://github.com/{PUBLIC_REPO}')
    return {
        'file': archive.name,
        'size': archive.stat().st_size,
        'sha256': actual_sha,
        'members': len(names),
    }


def _de10_bound_sources_sha256(release_dir: Path, image_output: Path, rootfs_sha: str,
                                 expected_sha256: str | None) -> str:
    """Bind a DE10 source archive digest to the sealed release via image.json and reproducibility.txt."""
    release_resolved = release_dir.resolve()
    output_resolved = image_output.resolve()
    if output_resolved == release_resolved or output_resolved.is_relative_to(release_resolved):
        raise ValueError('DE10 image output must not be inside the sealed release directory')
    evidence = json.loads(appliance.regular(release_dir / 'evidence.json').read_bytes(),
                          object_pairs_hook=appliance.unique)
    provenance = evidence.get('provenance') if isinstance(evidence, dict) else None
    if not isinstance(provenance, dict) or provenance.get('rootfs_sha256') != rootfs_sha:
        raise ValueError('release evidence.json does not match release.json image_sha256')
    receipt_sha = provenance.get('image_receipt_sha256', '')
    if not isinstance(receipt_sha, str) or HEX64_RE.fullmatch(receipt_sha) is None:
        raise ValueError('release evidence.json lacks a valid image_receipt_sha256')
    receipt_path = appliance.regular(image_output / 'image.json')
    if digest(receipt_path) != receipt_sha:
        raise ValueError('DE10 image.json differs from release evidence image_receipt_sha256')
    receipt = json.loads(receipt_path.read_bytes(), object_pairs_hook=appliance.unique)
    files = receipt.get('files') if isinstance(receipt, dict) else None
    if not isinstance(files, dict) or files.get('linux.img') != rootfs_sha:
        raise ValueError('DE10 image.json does not match release.json image_sha256')
    repro_expected = files.get('reproducibility.txt', '')
    if not isinstance(repro_expected, str) or HEX64_RE.fullmatch(repro_expected) is None:
        raise ValueError('DE10 image.json lacks a valid reproducibility.txt digest')
    repro_path = appliance.regular(image_output / 'reproducibility.txt')
    if digest(repro_path) != repro_expected:
        raise ValueError('DE10 reproducibility.txt differs from image.json')
    repro = {}
    for line in repro_path.read_text().splitlines():
        if '=' not in line:
            continue
        key, value = line.split('=', 1)
        if key in ('run_1_sha256', 'run_2_sha256', 'sources_sha256') and key in repro:
            raise ValueError(f'DE10 reproducibility.txt has duplicate {key}')
        repro[key] = value
    if repro.get('run_1_sha256') != rootfs_sha:
        raise ValueError('DE10 reproducibility.txt run_1_sha256 does not match release image_sha256')
    if 'run_2_sha256' in repro and repro['run_2_sha256'] != rootfs_sha:
        raise ValueError('DE10 reproducibility.txt run_2_sha256 does not match release image_sha256')
    bound_sha = repro.get('sources_sha256', '')
    if not isinstance(bound_sha, str) or HEX64_RE.fullmatch(bound_sha) is None:
        raise ValueError('DE10 reproducibility.txt lacks a valid sources_sha256')
    if files.get('linux-sources.tar') != bound_sha:
        raise ValueError('DE10 image.json linux-sources.tar differs from reproducibility.txt sources_sha256')
    if expected_sha256 is not None and expected_sha256 != bound_sha:
        raise ValueError('expected SHA-256 differs from DE10 image evidence sources_sha256')
    return bound_sha


def verify_release(release_dir: Path, *, board: str, archive: Path | None = None,
                   expected_sha256: str | None = None, image_output: Path | None = None) -> dict:
    """Verify a sealed appliance release bundle and its adjacent source archive."""
    appliance.selected_board(board)
    release_dir = Path(release_dir)
    bundle_files = ('rootfs.img', 'release.json', 'evidence.json')
    appliance.require_sealed_bundle(release_dir, bundle_files)
    manifest_path = appliance.regular(release_dir / 'release.json')
    manifest = appliance.load_manifest(manifest_path, board=board)
    rootfs_sha = manifest['image_sha256']
    if digest(appliance.regular(release_dir / 'rootfs.img')) != rootfs_sha:
        raise ValueError('release rootfs.img differs from release.json image_sha256')
    archive_path = release_dir.parent / _default_archive_name(board) if archive is None else Path(archive)
    if archive_path.resolve().is_relative_to(release_dir.resolve()):
        raise ValueError('source archive must live beside the sealed release directory, not inside it')
    if board == appliance.BOARD:
        if image_output is None:
            raise ValueError('DE10 source verification requires --image-output with image.json and reproducibility.txt')
        bound_sha = _de10_bound_sources_sha256(release_dir, Path(image_output), rootfs_sha, expected_sha256)
        checked = verify_de10_archive(archive_path, expected_sha256=bound_sha)
    else:
        if image_output is not None:
            raise ValueError('--image-output applies only to DE10 releases')
        checked = de25_sources_archive.verify(
            archive_path, expected_rootfs_sha256=rootfs_sha, expected_sha256=expected_sha256)
    appliance.require_sealed_bundle(release_dir, bundle_files)
    return {
        'board': board,
        'rootfs_sha256': rootfs_sha,
        'release_manifest_sha256': digest(manifest_path),
        'release_dir': str(release_dir),
        'archive_path': str(archive_path),
        'asset_name': asset_name(board, rootfs_sha),
        'size': checked['size'],
        'sha256': checked['sha256'],
        'sealed_bundle_preserved': True,
    }


def stage_assets(release_dir: Path, *, board: str, tag: str, output: Path,
                 archive: Path | None = None, expected_sha256: str | None = None,
                 image_output: Path | None = None, repo: str = PUBLIC_REPO) -> dict:
    """Stage content-keyed release assets and metadata without modifying the release dir."""
    _validate_repo(repo)
    _validate_tag(tag)
    release_dir = Path(release_dir)
    output = Path(output)
    release_resolved = release_dir.resolve()
    output_resolved = output.resolve()
    if output_resolved == release_resolved or output_resolved.is_relative_to(release_resolved):
        raise ValueError('staging output must not be inside the sealed release directory')
    if output.exists() or output.is_symlink():
        raise ValueError(f'staging output already exists: {output}')
    verified = verify_release(release_dir, board=board, archive=archive,
                              expected_sha256=expected_sha256, image_output=image_output)
    name = verified['asset_name']
    url = public_asset_url(tag, name, repo=repo)
    metadata = {
        'format': METADATA_FORMAT,
        'repository': repo,
        'release_tag': tag,
        'board': board,
        'rootfs_sha256': verified['rootfs_sha256'],
        'release_manifest_sha256': verified['release_manifest_sha256'],
        'asset_name': name,
        'sha256_asset_name': f'{name}.sha256',
        'size': verified['size'],
        'sha256': verified['sha256'],
        'url': url,
        'sealed_bundle_preserved': True,
    }
    output.mkdir(parents=True)
    staged_tar = output / name
    shutil.copyfile(verified['archive_path'], staged_tar)
    if digest(staged_tar) != verified['sha256']:
        raise ValueError('source archive changed during staging')
    staged_tar.chmod(0o444)
    sha_file = output / f'{name}.sha256'
    sha_file.write_text(f"{verified['sha256']}  {name}\n")
    sha_file.chmod(0o444)
    meta_file = output / f'{name}.json'
    meta_file.write_text(json.dumps(metadata, indent=2, sort_keys=True) + '\n')
    meta_file.chmod(0o444)
    return metadata


def check_published_release(release_doc: dict, metadata: dict, *, require_sha256_asset: bool = True) -> dict:
    """Verify a GitHub Release API document carries the expected public source assets."""
    if not isinstance(release_doc, dict) or not isinstance(metadata, dict):
        raise ValueError('release document and metadata must be JSON objects')
    repo = _validate_repo(metadata.get('repository', ''))
    tag = _validate_tag(metadata.get('release_tag', ''))
    name = metadata.get('asset_name', '')
    if name != asset_name(metadata.get('board', ''), metadata.get('rootfs_sha256', '')):
        raise ValueError(f'metadata asset_name does not match board/rootfs_sha256: {name!r}')
    expected_url = public_asset_url(tag, name, repo=repo)
    if metadata.get('url') != expected_url:
        raise ValueError(f'metadata url differs from canonical public URL: {expected_url}')
    if release_doc.get('draft') is not False:
        raise ValueError('GitHub release must be published (not draft)')
    if release_doc.get('tag_name') != tag:
        raise ValueError(f'GitHub release tag {release_doc.get("tag_name")!r} does not match {tag!r}')
    assets = {item.get('name'): item for item in release_doc.get('assets', ()) if isinstance(item, dict)}
    if name not in assets:
        raise ValueError(f'GitHub release lacks asset {name}')
    asset = assets[name]
    if asset.get('size') != metadata.get('size'):
        raise ValueError(f'published asset {name} size {asset.get("size")!r} != {metadata.get("size")!r}')
    if asset.get('browser_download_url') != expected_url:
        raise ValueError(f'published asset {name} URL {asset.get("browser_download_url")!r} != {expected_url!r}')
    if 'digest' in asset and asset['digest'] is not None:
        want_digest = f"sha256:{metadata.get('sha256')}"
        if asset['digest'] != want_digest:
            raise ValueError(f'published asset {name} digest {asset["digest"]!r} != {want_digest!r}')
    sha_name = metadata.get('sha256_asset_name') or f'{name}.sha256'
    if require_sha256_asset:
        if sha_name not in assets:
            raise ValueError(f'GitHub release lacks checksum sidecar asset {sha_name}')
        sha_url = public_asset_url(tag, sha_name, repo=repo)
        if assets[sha_name].get('browser_download_url') != sha_url:
            raise ValueError(f'published checksum asset URL {assets[sha_name].get("browser_download_url")!r} != {sha_url!r}')
    return {
        'verified': True,
        'repository': repo,
        'release_tag': tag,
        'asset_name': name,
        'url': expected_url,
        'sha256': metadata['sha256'],
        'size': metadata['size'],
        'digest_checked': bool(asset.get('digest')),
    }


def _fetch_release_doc(repo: str, tag: str) -> dict:
    _validate_repo(repo)
    _validate_tag(tag)
    out = subprocess.check_output(
        ['gh', 'api', f'repos/{repo}/releases/tags/{tag}'], text=True)
    return json.loads(out)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest='command', required=True)

    ver = sub.add_parser('verify', help='verify a sealed release bundle and adjacent source archive')
    ver.add_argument('--release', required=True, type=Path)
    ver.add_argument('--board', choices=tuple(appliance.PROFILES), required=True)
    ver.add_argument('--archive', type=Path)
    ver.add_argument('--sha256')
    ver.add_argument('--image-output', type=Path, help='DE10 image output holding image.json and reproducibility.txt')

    stg = sub.add_parser('stage', help='stage content-keyed GitHub Release assets and metadata')
    stg.add_argument('--release', required=True, type=Path)
    stg.add_argument('--board', choices=tuple(appliance.PROFILES), required=True)
    stg.add_argument('--tag', required=True)
    stg.add_argument('--output', required=True, type=Path)
    stg.add_argument('--archive', type=Path)
    stg.add_argument('--sha256')
    stg.add_argument('--image-output', type=Path, help='DE10 image output holding image.json and reproducibility.txt')

    chk = sub.add_parser('check-published', help='verify a published GitHub Release contains the expected assets')
    chk.add_argument('--metadata', required=True, type=Path)
    chk.add_argument('--release-json', type=Path, help='offline GitHub Release API JSON fixture')
    chk.add_argument('--allow-missing-sha256-asset', action='store_true')

    args = parser.parse_args(argv)
    try:
        if args.command == 'verify':
            result = verify_release(args.release, board=args.board, archive=args.archive,
                                    expected_sha256=args.sha256, image_output=args.image_output)
        elif args.command == 'stage':
            result = stage_assets(args.release, board=args.board, tag=args.tag, output=args.output,
                                  archive=args.archive, expected_sha256=args.sha256,
                                  image_output=args.image_output)
        else:
            metadata = json.loads(appliance.regular(args.metadata).read_text())
            release_doc = (json.loads(appliance.regular(args.release_json).read_text())
                           if args.release_json is not None
                           else _fetch_release_doc(metadata.get('repository', ''), metadata.get('release_tag', '')))
            result = check_published_release(
                release_doc, metadata, require_sha256_asset=not args.allow_missing_sha256_asset)
    except (OSError, ValueError, KeyError, tarfile.TarError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'release-sources: {error}\n')
    print(json.dumps(result, indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
