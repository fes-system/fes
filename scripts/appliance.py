#!/usr/bin/env python3
"""Export verified appliance releases and reproducible stable bootstrap images."""
import argparse
from dataclasses import asdict, dataclass
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import struct
import subprocess
import sys
import tempfile
import unicodedata

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

try:
    from . import platform as fes_platform
    from .media_inputs import digest
except ImportError:
    import platform as fes_platform
    from media_inputs import digest
try:
    from .image_passes import validate_image_passes
except ImportError:
    from image_passes import validate_image_passes

FORMAT = 1
BOARD = 'de10-nano'
BOOT_ABI = 'fes-bootstrap-v1'
MAX_IMAGE_SIZE = (4 << 30) - 1
MAX_MANIFEST_SIZE = 8192
MANIFEST_FIELDS = {'format','board','boot_abi','version','kernel_sha256','image_sha256','image_size','fes_revision','fogcast_revision','runtime_revision'}
OPTIONAL_MANIFEST_FIELDS = {'image_passes'}
BOOTSTRAP_RECIPE_FILES = ('scripts/appliance.py','scripts/appliance_inside.py','scripts/media.py',
                          'scripts/media_container.py','scripts/media_inputs.py','scripts/media_uboot.py',
                          'scripts/platform.py','scripts/de25_appliance.py')
PROFILES = {BOARD: 'native-integration-dev', 'de25-nano': 'de25-nano'}
BOOTSTRAP_FIRMWARE_DIRECTORY = 'image/firmware/rtl_bt'
BOOTSTRAP_FIRMWARE_NAMES = ('rtl8821c_fw.bin', 'rtl8821c_config.bin',
                            'rtl8761bu_fw.bin', 'rtl8761bu_config.bin',
                            'LICENCE.rtlwifi_firmware.txt')


def canonical(data):
    return (json.dumps(data, sort_keys=True, separators=(',', ':'), ensure_ascii=False) + '\n').encode()


def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError('duplicate JSON field: ' + key)
        result[key] = value
    return result


def regular(path):
    path = Path(path)
    if not stat.S_ISREG(path.lstat().st_mode):
        raise ValueError('input must be a regular non-symlink file: ' + str(path))
    return path


def selected_board(board):
    if type(board) is not str or board not in (BOARD, 'de25-nano'):
        raise ValueError('unsupported selected release board')
    return board


def bootstrap_architecture(board):
    return 'aarch64' if selected_board(board) == 'de25-nano' else 'armv7'


def selection(board, profile, factory):
    selected_board(board)
    profile = PROFILES[board] if profile is None else profile
    if profile != PROFILES[board]:
        raise ValueError('appliance profile differs from independently selected board')
    if board == BOARD and factory is not None:
        raise ValueError('--factory applies only to explicitly selected DE25')
    if board != BOARD and factory is None:
        raise ValueError('DE25 appliance selection requires --factory')
    return profile


def add_selection_arguments(parser):
    parser.add_argument('--board', choices=list(PROFILES), default=BOARD)
    parser.add_argument('--profile', choices=list(PROFILES.values()))
    parser.add_argument('--factory', type=Path, help='verified DE25 managed-factory directory')


def media_container(root, runtime, lock, board):
    if selected_board(board) == BOARD:
        return cached_media_container(root, runtime, lock)
    from scripts.media_container import ensure_media_tools
    return ensure_media_tools(root, runtime)


def validate_manifest(data, *, board=BOARD):
    selected_board(board)
    if not isinstance(data,dict) or not MANIFEST_FIELDS <= set(data) or set(data) - MANIFEST_FIELDS - OPTIONAL_MANIFEST_FIELDS:
        raise ValueError('release manifest has missing or unknown fields')
    if type(data['format']) is not int or data['format'] != FORMAT or data['board'] != board or data['boot_abi'] != BOOT_ABI:
        raise ValueError('unsupported release format, board or boot ABI')
    version = data['version']
    if (not isinstance(version,str) or not version or len(version.encode()) > 128 or version.strip() != version
            or any(unicodedata.category(c) == 'Cc' for c in version)):
        raise ValueError('invalid release version')
    for name in ('kernel_sha256','image_sha256'):
        if not isinstance(data[name],str) or not re.fullmatch('[0-9a-f]{64}',data[name]):
            raise ValueError('invalid release digest')
    for name in ('fes_revision','fogcast_revision','runtime_revision'):
        if not isinstance(data[name],str) or not re.fullmatch('[0-9a-f]{40}',data[name]):
            raise ValueError('invalid release revision')
    if type(data['image_size']) is not int or not 2048 <= data['image_size'] <= MAX_IMAGE_SIZE:
        raise ValueError('invalid release image size')
    if 'image_passes' in data and (type(data['image_passes']) is not int or not 1 <= data['image_passes'] <= (1 << 63) - 1):
        raise ValueError('invalid release image passes')
    return data


def manifest_image_passes(data):
    return data.get('image_passes', 2)


def recorded_image_passes(directory, manifest):
    """Pass count from an optional manifest field or the evidence sidecar.

    Releases keep build pass evidence outside the target update manifest.
    """
    passes = manifest_image_passes(manifest)
    evidence = Path(directory)/'evidence.json'
    if not evidence.is_file():
        return passes
    data = json.loads(regular(evidence).read_bytes(), object_pairs_hook=unique)
    if isinstance(data, dict) and 'image_passes' in data:
        return validate_image_passes(data['image_passes'])
    return passes


def load_manifest(path, *, board=BOARD):
    selected_board(board)
    with regular(path).open('rb') as stream:
        raw = stream.read(MAX_MANIFEST_SIZE + 1)
    if len(raw) > MAX_MANIFEST_SIZE:
        raise ValueError('release manifest is too large')
    return validate_manifest(json.loads(raw,object_pairs_hook=unique), board=board)


def validate_static_arm(path, architecture='armv7'):
    if architecture not in ('armv7', 'aarch64'):
        raise ValueError('unsupported static ARM architecture')
    path = regular(path)
    size = path.stat().st_size
    if size < 84 or size > 24 << 20:
        raise ValueError('bootstrap ELF size is invalid')
    with path.open('rb') as stream:
        wide = architecture == 'aarch64'
        header_size, segment_size = (64, 56) if wide else (52, 32)
        header = stream.read(header_size)
        if header[:7] != b'\x7fELF' + bytes((2 if wide else 1, 1, 1)):
            raise ValueError('bootstrap ELF class or byte order differs from selected ARM target')
        layout = '<HHIQQQIHHHHHH' if wide else '<HHIIIIIHHHHHH'
        kind,machine,version,entry,phoff,_,flags,ehsize,phsize,phnum,_,_,_ = struct.unpack_from(layout,header,16)
        if (kind != 2 or machine != (183 if wide else 40) or version != 1
                or (flags != 0 if wide else flags >> 24 != 5) or ehsize != header_size
                or phsize != segment_size or not 1 <= phnum <= 128 or phoff < header_size
                or phoff + phnum*phsize > size):
            raise ValueError('bootstrap must be a static executable for the selected ARM ABI')
        executable_entry = False
        stream.seek(phoff)
        for _ in range(phnum):
            segment = stream.read(segment_size)
            if wide:
                ptype,pflags,offset,address,_,filesz,memsz,_ = struct.unpack('<IIQQQQQQ',segment)
            else:
                ptype,offset,address,_,filesz,memsz,pflags,_ = struct.unpack('<IIIIIIII',segment)
            if ptype in (2,3):
                raise ValueError('bootstrap may not require a dynamic loader')
            if offset + filesz > size or filesz > memsz:
                raise ValueError('invalid bootstrap ELF segment')
            if ptype == 1 and pflags & 1 and address <= entry < address + filesz:
                executable_entry = True
        if not executable_entry:
            raise ValueError('bootstrap ELF entry is not in an executable load segment')
    return digest(path)


def validate_ext4(path):
    path = regular(path)
    size = path.stat().st_size
    if not 2048 <= size <= MAX_IMAGE_SIZE:
        raise ValueError('ext4 image size is outside supported bounds')
    with path.open('rb') as stream:
        stream.seek(1024)
        sb = stream.read(1024)
    magic, = struct.unpack_from('<H',sb,56)
    compat,incompat,rocompat = struct.unpack_from('<III',sb,92)
    block_log, = struct.unpack_from('<I',sb,24)
    blocks, = struct.unpack_from('<I',sb,4)
    if incompat & 0x80:
        blocks += struct.unpack_from('<I',sb,336)[0] << 32
    # Known Linux 4.19 ext4 features emitted by the selected Buildroot recipe.
    # In particular exclude newer orphan_file, fast_commit and casefold formats.
    if (magic != 0xef53 or not incompat & 0x40 or compat & ~0x3c or incompat & ~0x2c2
            or rocompat & ~0x46b or block_log > 2 or not blocks or blocks*(1024 << block_log) > size):
        raise ValueError('ext4 features or geometry differ from locked-kernel compatibility')
    return {'compat':compat,'incompat':incompat,'ro_compat':rocompat,'block_size':1024 << block_log}


@dataclass(frozen=True)
class ReleaseProvenance:
    fes_revision: str
    fogcast_revision: str
    runtime_revision: str
    rootfs_sha256: str
    kernel_sha256: str
    image_receipt_sha256: str
    verification_sha256: str
    qemu_log_sha256: str
    image_passes: int = 2

    def __post_init__(self):
        if type(self.image_passes) is not int or self.image_passes not in (1, 2):
            raise ValueError("invalid provenance image passes")
        for name,value in asdict(self).items():
            if name == "image_passes":
                continue
            width = 40 if name.endswith('_revision') else 64
            if not isinstance(value,str) or not re.fullmatch('[0-9a-f]{'+str(width)+'}',value):
                raise ValueError('invalid release provenance: ' + name)


@dataclass(frozen=True)
class ReleaseResult:
    directory: Path
    @property
    def image(self): return self.directory/'rootfs.img'
    @property
    def manifest(self): return self.directory/'release.json'
    @property
    def evidence(self): return self.directory/'evidence.json'


@dataclass(frozen=True)
class BootstrapResult:
    directory: Path
    @property
    def image(self): return self.directory/'linux.img'
    @property
    def evidence(self): return self.directory/'evidence.json'


def sync_directory(path):
    descriptor = os.open(path,os.O_RDONLY|os.O_DIRECTORY)
    try: os.fsync(descriptor)
    finally: os.close(descriptor)


def seal(path):
    for child in path.iterdir():
        child.chmod(0o444)
        with child.open('rb') as stream: os.fsync(stream.fileno())
    sync_directory(path)


def publish(scratch,output):
    # Destination directories are immutable and nonempty. rename cannot replace
    # an existing release. No current pointer is changed by these operations.
    seal(scratch)
    try: scratch.rename(output)
    except OSError:
        scratch.chmod(0o700)
        raise
    output.chmod(0o555)
    sync_directory(output)
    sync_directory(output.parent)


def require_sealed_bundle(path,names):
    path=Path(path)
    info=path.lstat()
    if not stat.S_ISDIR(info.st_mode) or stat.S_IMODE(info.st_mode)!=0o555:
        raise ValueError('existing artifact directory is not sealed')
    if {child.name for child in path.iterdir()}!=set(names):
        raise ValueError('existing artifact has unexpected entries')
    for name in names:
        if stat.S_IMODE(regular(path/name).stat().st_mode)!=0o444:
            raise ValueError('existing artifact file is not sealed: '+name)


def bootstrap_firmware(root, *, board=BOARD):
    """Firmware needed by built-in DE25 USB drivers before managed-root switch."""
    if selected_board(board) == BOARD:
        return {}
    directory = Path(root)/BOOTSTRAP_FIRMWARE_DIRECTORY
    entries = {}
    for line in regular(directory/'SHA256SUMS').read_text().splitlines():
        match = re.fullmatch(r'([0-9a-f]{64})  ([A-Za-z0-9_.-]+)', line)
        if not match or match[2] in entries:
            raise ValueError('invalid bootstrap firmware checksum inventory')
        entries[match[2]] = match[1]
    if set(entries) != set(BOOTSTRAP_FIRMWARE_NAMES):
        raise ValueError('bootstrap firmware checksum inventory differs')
    for name, expected in entries.items():
        if digest(regular(directory/name)) != expected:
            raise ValueError('bootstrap firmware checksum differs: '+name)
    return {str(Path(BOOTSTRAP_FIRMWARE_DIRECTORY)/name): entries[name]
            for name in BOOTSTRAP_FIRMWARE_NAMES} | {
                str(Path(BOOTSTRAP_FIRMWARE_DIRECTORY)/'SHA256SUMS'): digest(directory/'SHA256SUMS')}


def bootstrap_recipe(root, *, board=BOARD):
    return {name:digest(regular(Path(root)/name)) for name in BOOTSTRAP_RECIPE_FILES} | bootstrap_firmware(root, board=board)


def bootstrap_identity(binary_sha,factory,container,assembly_revision,recipe,platform_build=None,*,board=BOARD):
    architecture=bootstrap_architecture(board)
    if factory.get('board')!=board:raise ValueError('factory differs from selected bootstrap board')
    payload={'binary':binary_sha,'factory':factory,'container_identity':container,
        'assembly_revision':assembly_revision,'assembly_recipe':recipe}
    if platform_build is not None:
        payload['platform_build']=fes_platform.validate_platform_build(platform_build,architecture=architecture)
    return hashlib.sha256(canonical(payload)).hexdigest()


def release_manifest(rootfs,*,version,provenance,image_passes=2,board=BOARD):
    selected_board(board)
    if type(image_passes) is not int or image_passes not in (1,2):
        raise ValueError('image passes must be 1 or 2')
    # The pass count stays out of this object. Deployed DecodeManifest
    # allow-lists reject any added field; evidence.json records image_passes.
    data = {'format':FORMAT,'board':board,'boot_abi':BOOT_ABI,'version':version,
        'kernel_sha256':provenance.kernel_sha256,'image_sha256':provenance.rootfs_sha256,
        'image_size':regular(rootfs).stat().st_size,'fes_revision':provenance.fes_revision,
        'fogcast_revision':provenance.fogcast_revision,'runtime_revision':provenance.runtime_revision}
    return validate_manifest(data, board=board)


def export_release(output,rootfs,kernel,*,version,provenance,image_passes=None,board=BOARD):
    """Export caller-verified raw inputs, checking their explicit receipt hashes.

    The CLI obtains provenance from current cold-build validation. This lower
    level function does not independently establish the provenance's origin or
    the board/ELF identity inside the rootfs. The board must be selected by the
    verified image assembler; the default board remains DE10.
    """
    selected_board(board)
    output = Path(output); rootfs = regular(rootfs); kernel = regular(kernel)
    if digest(rootfs) != provenance.rootfs_sha256: raise ValueError('rootfs differs from verified provenance')
    if digest(kernel) != provenance.kernel_sha256: raise ValueError('kernel differs from locked provenance')
    features = validate_ext4(rootfs)
    image_passes = provenance.image_passes if image_passes is None else image_passes
    if image_passes != provenance.image_passes:
        raise ValueError("release pass count differs from verified image")
    if type(image_passes) is not int or image_passes not in (1,2): raise ValueError('image passes must be 1 or 2')
    manifest = release_manifest(rootfs,version=version,provenance=provenance,image_passes=image_passes,board=board)
    evidence = {'format':1,'kind':'fes-appliance-release','provenance':asdict(provenance),
        'manifest_sha256':hashlib.sha256(canonical(manifest)).hexdigest(),'ext4_features':features,'hardware':'not-run'}
    evidence['image_passes'] = image_passes
    result = ReleaseResult(output)
    if output.exists() or output.is_symlink():
        expected_files=('rootfs.img','release.json','evidence.json')
        require_sealed_bundle(output,expected_files)
        if (regular(result.manifest).read_bytes()!=canonical(manifest) or regular(result.evidence).read_bytes()!=canonical(evidence)
                or digest(regular(result.image))!=provenance.rootfs_sha256):
            raise ValueError('immutable release destination differs')
        return result
    output.parent.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.release-',dir=output.parent) as temporary:
        scratch = Path(temporary)/'bundle'; scratch.mkdir()
        shutil.copyfile(rootfs,scratch/'rootfs.img')
        if digest(scratch/'rootfs.img') != provenance.rootfs_sha256: raise ValueError('rootfs changed during export')
        (scratch/'release.json').write_bytes(canonical(manifest))
        (scratch/'evidence.json').write_bytes(canonical(evidence))
        publish(scratch,output)
    return result


SOURCES_NAME='linux-sources.tar'
DE25_SOURCES_NAME='fes-de25-sources.tar'


def export_release_sources(release,image_output):
    """Place the image's corresponding-source archive beside its sealed release.

    The archive sits in the release's parent directory, keyed by rootfs SHA-256
    in the default layout, so the sealed release bundle keeps its exact files.
    Its digest must match the image build's evidence.
    """
    image_output=Path(image_output)
    evidence=dict(line.split('=',1) for line in regular(image_output/'reproducibility.txt').read_text().splitlines() if '=' in line)
    expected=evidence.get('sources_sha256','')
    if not re.fullmatch('[0-9a-f]{64}',expected):
        raise ValueError('image evidence names no corresponding-source archive; rebuild the image')
    source=regular(image_output/SOURCES_NAME)
    if digest(source)!=expected: raise ValueError('corresponding-source archive differs from image evidence')
    destination=Path(release).parent/SOURCES_NAME
    if destination.exists() or destination.is_symlink():
        if digest(regular(destination))!=expected:
            raise ValueError('existing corresponding-source archive differs: '+str(destination))
        return destination
    temporary=destination.with_name(f'.{SOURCES_NAME}.{os.getpid()}')
    try:
        shutil.copyfile(source,temporary)
        if digest(temporary)!=expected: raise ValueError('corresponding-source archive changed during export')
        temporary.chmod(0o444)
        with temporary.open('rb') as stream: os.fsync(stream.fileno())
        temporary.rename(destination)
    finally:
        temporary.unlink(missing_ok=True)
    sync_directory(destination.parent)
    return destination


def export_de25_release_sources(release,archive,*,expected_sha256=None):
    """Verify and place a DE25 corresponding-source archive beside its sealed release."""
    release=Path(release)
    require_sealed_bundle(release,('rootfs.img','release.json','evidence.json'))
    manifest=load_manifest(release/'release.json',board='de25-nano')
    from scripts import de25_sources_archive
    source=regular(archive)
    verified=de25_sources_archive.verify(
        source,expected_rootfs_sha256=manifest['image_sha256'],expected_sha256=expected_sha256)
    expected=verified['sha256']
    destination=release.parent/DE25_SOURCES_NAME
    if destination.exists() or destination.is_symlink():
        if digest(regular(destination))!=expected:
            raise ValueError('existing DE25 corresponding-source archive differs: '+str(destination))
        return destination
    temporary=destination.with_name(f'.{DE25_SOURCES_NAME}.{os.getpid()}')
    try:
        shutil.copyfile(source,temporary)
        if digest(temporary)!=expected: raise ValueError('DE25 corresponding-source archive changed during export')
        temporary.chmod(0o444)
        with temporary.open('rb') as stream: os.fsync(stream.fileno())
        temporary.rename(destination)
    finally:
        temporary.unlink(missing_ok=True)
    sync_directory(destination.parent)
    return destination


def cached_media_container(root,runtime,lock):
    """Require the existing pinned container; this operation never builds/pulls."""
    try: from . import media_container
    except ImportError: import media_container
    hasher = hashlib.sha256()
    for name in media_container.CONTEXT_FILES:
        data=(Path(root)/'containers/boot-media'/name).read_bytes()
        hasher.update(name.encode()+b'\0'+len(data).to_bytes(8,'big')+data)
    tag=f'fes-boot-media:{hasher.hexdigest()}-{os.getuid()}-{os.getgid()}'
    inspected=subprocess.run([runtime,'image','inspect',tag],capture_output=True,text=True)
    if inspected.returncode:
        raise ValueError('pinned boot-media tool container is not cached; provision it separately')
    packages_sha=(Path(root)/'containers/boot-media/packages.sha256').read_text().strip()
    if lock.layout!='de10-nano-mister-v1' or not os.getuid() or not os.getgid():
        raise ValueError('pinned boot-media requires the selected layout and non-root caller')
    expected={'org.fes.media.base':media_container.BASE,'org.fes.media.context-sha256':hasher.hexdigest(),
        'org.fes.media.packages-sha256':packages_sha,'org.fes.media.uid':str(os.getuid()),'org.fes.media.gid':str(os.getgid())}
    try:
        record,=json.loads(inspected.stdout)
        image=record['Id'];config=record['Config']
        if (not re.fullmatch('sha256:[0-9a-f]{64}',image) or config.get('User')!='builder'
                or any(config.get('Labels',{}).get(k)!=v for k,v in expected.items())):
            raise ValueError('cached boot-media container differs from pinned identity')
    except (KeyError,TypeError,json.JSONDecodeError) as error:
        raise ValueError('invalid cached boot-media inspection') from error
    arguments=[runtime,'run','--rm','--pull=never','--network=none','--cap-drop=ALL','--security-opt=no-new-privileges','--entrypoint','python3',image]
    actual=subprocess.check_output([*arguments,'-c',media_container.PACKAGE_QUERY],text=True).strip()
    identity=subprocess.check_output([*arguments,'-c',"import os; print(f'{os.getuid()}:{os.getgid()}')"],text=True).strip()
    if actual!=packages_sha or identity!=f'{os.getuid()}:{os.getgid()}':
        raise ValueError('cached boot-media package set or user differs from pin')
    return image


def assemble_bootstrap(output,bootstrap_binary,factory_manifest,kernel,*,runner,binary_source_revision=None,assembly_revision=None,platform_build=None,board=BOARD):
    """Build two independent bootstrap files using a supplied pinned media Runner.

    binary_source_revision is supplied only by an integrator that built this
    binary from that clean selected revision. Otherwise evidence says unproven.
    assembly_revision similarly identifies the selected FES assembly source.
    Output and temporary paths must be inside the supplied Runner filesystem.
    """
    architecture=bootstrap_architecture(board)
    output=Path(output); binary_sha=validate_static_arm(bootstrap_binary,architecture)
    factory=load_manifest(factory_manifest,board=board)
    if digest(regular(kernel))!=factory['kernel_sha256']: raise ValueError('factory and bootstrap kernel differ')
    if assembly_revision is not None and not re.fullmatch('[0-9a-f]{40}',assembly_revision):
        raise ValueError('invalid bootstrap assembly revision')
    if platform_build is not None:
        platform_build=fes_platform.validate_platform_build(platform_build,architecture=architecture)
        if binary_source_revision is not None and platform_build['fogcast_revision']!=binary_source_revision:
            raise ValueError('platform build FogCast revision differs from bootstrap source revision')
    elif binary_source_revision is not None or assembly_revision is not None:
        raise ValueError('source-bound bootstrap requires platform build provenance')
    recipe=bootstrap_recipe(runner.root,board=board)
    output.parent.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.bootstrap-',dir=output.parent) as temporary:
        scratch=Path(temporary)
        # Snapshot mutable caller paths and bind exactly what enters both passes.
        binary=scratch/'fes-boot'; shutil.copyfile(bootstrap_binary,binary)
        factory_path=scratch/'factory.json'; factory_path.write_bytes(canonical(factory))
        if digest(binary)!=binary_sha: raise ValueError('bootstrap binary changed during snapshot')
        results=[]
        for name in ('first.img','second.img'):
            command=['python3','/work/scripts/appliance_inside.py','assemble','--output',runner.path(scratch/name),
                '--binary',runner.path(binary),'--factory',runner.path(factory_path),'--board',board]
            results.append(json.loads(runner.disk(command)))
        first,second=results
        if first!=second or digest(scratch/'first.img')!=first['image_sha256'] or digest(scratch/'second.img')!=first['image_sha256']:
            raise ValueError('bootstrap two-pass reproducibility failed')
        if bootstrap_recipe(runner.root,board=board)!=recipe:
            raise ValueError('bootstrap assembly recipe changed during construction')
        evidence={'format':1,'kind':'fes-stable-bootstrap','boot_abi':BOOT_ABI,'board':board,'bootstrap_sha256':first['image_sha256'],
            'bootstrap_binary_sha256':binary_sha,'binary_source_revision':binary_source_revision,
            'binary_source_proven':binary_source_revision is not None,
            'assembly_revision':assembly_revision,'assembly_recipe':recipe,'assembly_source_proven':assembly_revision is not None,
            'classification':'source-bound-host-artifact' if binary_source_revision and assembly_revision and platform_build else 'diagnostic-unproven-source',
            'kernel_sha256':factory['kernel_sha256'],
            'factory_image_sha256':factory['image_sha256'],'factory_manifest_sha256':digest(factory_path),
            'container_identity':runner.container,'tool_evidence':first,'two_pass_reproducibility':'pass','hardware':'not-run'}
        if platform_build is not None:
            evidence['platform_build']=platform_build
        result=BootstrapResult(output)
        if output.exists() or output.is_symlink():
            require_sealed_bundle(output,('linux.img','evidence.json'))
            if regular(result.evidence).read_bytes()!=canonical(evidence) or digest(regular(result.image))!=first['image_sha256']:
                raise ValueError('immutable bootstrap destination differs')
            return result
        bundle=scratch/'bundle';bundle.mkdir();shutil.move(scratch/'first.img',bundle/'linux.img')
        (bundle/'evidence.json').write_bytes(canonical(evidence));publish(bundle,output)
    return result


def verified_inputs(root,profile,*,board=BOARD,factory=None):
    selection(board, profile, factory)
    if board != BOARD:
        from scripts import de25_appliance
        return de25_appliance.verified_inputs(root, profile, factory)
    # Existing modules use script-style imports; keep this import boundary local.
    sys.path.insert(0,str(Path(__file__).resolve().parent))
    import media
    from media_inputs import MediaLock,resolve_payloads
    if media.cold_build.git(root,'status','--porcelain','--untracked-files=all','--ignore-submodules=all'):
        raise ValueError('appliance release requires a clean committed FES checkout')
    image_fingerprint,_host_fingerprint,fogcast,env=media.select(root,profile)
    cold=media.cold_build.load_verified_image(root/'out'/profile,image_fingerprint)
    lock=MediaLock.load(root/'boot-media.lock.toml')
    cache=root/'out/work/boot-media'/('image-creator-'+lock.commit)
    if not cache.is_dir(): raise ValueError('locked boot payload cache is absent; provision it separately')
    payloads=resolve_payloads(root,lock,media.cold_build.run)
    import tomllib
    configuration=tomllib.loads((root/'profiles'/(profile+'.toml')).read_text())
    revisions=media.cold_build.validate(root,configuration)
    software = cold.get('software_provenance', {'fogcast': revisions['FogCast'], 'runtime': revisions['libmister-runtime']})
    p=ReleaseProvenance(cold['fes_revision'],software['fogcast'],software['runtime'],
        cold['rootfs_sha256'],lock.kernel.sha256,cold['image_receipt_sha256'],cold['verification_sha256'],cold['qemu_log_sha256'],cold['image_passes'])
    return root/'out'/profile/'linux.img',payloads.kernel,p,fogcast,env,lock


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    commands=parser.add_subparsers(dest='command',required=True)
    for command in ('release','bootstrap'):
        child=commands.add_parser(command);add_selection_arguments(child)
        child.add_argument('--output',type=Path)
        if command=='release':
            child.add_argument('--version',required=True);child.add_argument('--image-passes',type=int,default=validate_image_passes(),choices=(1,2))
            child.add_argument('--sources-archive',type=Path,help='verified DE25 corresponding-source archive to place beside the release')
            child.add_argument('--sources-sha256',help='expected SHA-256 of --sources-archive')
        else:
            child.add_argument('--release',type=Path,required=True)
    args=parser.parse_args();root=Path(__file__).resolve().parents[1]
    try:
        args.profile=selection(args.board,args.profile,args.factory)
        board_args={} if args.board==BOARD else {'board':args.board,'factory':args.factory}
        artifact_args={} if args.board==BOARD else {'board':args.board}
        if args.command == 'release':
            validate_image_passes(args.image_passes)
            if args.board==BOARD and (args.sources_archive is not None or args.sources_sha256 is not None):
                raise ValueError('--sources-archive and --sources-sha256 apply only to DE25 releases')
            if args.sources_sha256 is not None and args.sources_archive is None:
                raise ValueError('--sources-sha256 requires --sources-archive')
        if args.output is not None:
            args.output=args.output.resolve()
            if args.command=='bootstrap' and not args.output.is_relative_to(root):
                raise ValueError('bootstrap output must be inside the FES checkout')
        sys.path.insert(0,str(root/'scripts'));import media
        with media.operation(root,args.profile,**artifact_args):
            rootfs,kernel,p,fogcast,env,lock=verified_inputs(root,args.profile,**board_args)
            if args.command=='release':
                if p.image_passes != args.image_passes:
                    raise ValueError('release pass count differs from verified image')
                version=args.version
                manifest=release_manifest(rootfs,version=version,provenance=p,image_passes=args.image_passes,**artifact_args)
                # Identical rootfs and manifest bytes can carry one- or two-pass evidence.
                output=args.output or root/'out'/args.profile/'appliance/releases'/p.rootfs_sha256/(hashlib.sha256(canonical(manifest)).hexdigest()+f'-{p.image_passes}pass')
                result=export_release(output,rootfs,kernel,version=version,provenance=p,image_passes=args.image_passes,**artifact_args)
                if args.board==BOARD:
                    export_release_sources(result.directory,root/'out'/args.profile)
                elif args.sources_archive is not None:
                    export_de25_release_sources(result.directory,args.sources_archive,expected_sha256=args.sources_sha256)
            else:
                factory=load_manifest(args.release/'release.json',**artifact_args)
                if recorded_image_passes(args.release, factory) != p.image_passes:
                    raise ValueError('release pass count differs from verified image')
                if factory!=release_manifest(rootfs,version=factory['version'],provenance=p,**artifact_args) or digest(regular(args.release/'rootfs.img'))!=p.rootfs_sha256:
                    raise ValueError('release differs from current verified cold image')
                runtime=os.environ.get('CONTAINER_RUNTIME','docker')
                container=media_container(root,runtime,lock,args.board)
                runner=object.__new__(media.Runner);runner.root=root;runner.runtime=runtime;runner.container=container
                scratch_root=root/'out/tmp';scratch_root.mkdir(parents=True,exist_ok=True)
                with tempfile.TemporaryDirectory(prefix='fes-boot-build-',dir=scratch_root) as temporary:
                    binary=Path(temporary)/'fes-boot'
                    factory_snapshot=Path(temporary)/'factory.json'
                    factory_snapshot.write_bytes(canonical(factory))
                    build_args={} if args.board==BOARD else {'architecture':bootstrap_architecture(args.board)}
                    binary_sha,platform_build=fes_platform.build_static_arm(root,fogcast,binary,env,**build_args)
                    assembly_revision=media.cold_build.git(root,'rev-parse','HEAD')
                    identity=bootstrap_identity(binary_sha,factory,container,assembly_revision,bootstrap_recipe(root,board=args.board),platform_build,**artifact_args)
                    output=args.output or root/'out'/args.profile/'appliance/bootstrap'/identity
                    result=assemble_bootstrap(output,binary,factory_snapshot,kernel,runner=runner,
                        binary_source_revision=platform_build['fogcast_revision'],assembly_revision=assembly_revision,platform_build=platform_build,**artifact_args)
        print(result.directory)
        print('Host-only artifact; hardware acceptance not run.')
    except (OSError,ValueError,subprocess.CalledProcessError) as error:
        parser.exit(1,f'appliance: {error}\n')


if __name__=='__main__':main()
