"""GPU inventory detection and macOS/Linux process/FD inspection for gpu_lease."""
import os
from pathlib import Path
import plistlib
import re
import subprocess
import sys
import time

ID_RE = re.compile(r'[A-Za-z0-9._+-]+\Z')
NVIDIA_RE = re.compile(r'^GPU\s+(\d+)\s*:', re.M)
ROCM_RE = re.compile(r'^GPU\s*\[(\d+)\]|^GPU\s+(\d+)\s*:', re.M)
PROC_ROOT = Path('/proc')
# macOS has no procfs: process identity, ancestry and argv come from libproc
# and sysctl, and the lease directory's filesystem from statfs(2).
DARWIN = sys.platform == 'darwin'
VENDORS = ('amd', 'nvidia', 'apple')
# Normal ioreg refresh interval after the initial Metal client discovery window.
APPLE_CLIENT_POLL = 0.5
# Force scans briefly after launch/grant so short redirected routes can prove
# Metal use even when inventory detection cached a pre-launch snapshot.
APPLE_CLIENT_DISCOVERY_WINDOW = 0.5
# Deano-approved defaults (fes#874): an owner runs at most 4 phase-lease jobs at once.
DEFAULT_JOB_SLOTS = 4
MAX_JOB_SLOTS = 256
KFD_NODES = '/sys/class/kfd/kfd/topology/nodes'
IOUSERCLIENT_CREATOR_RE = re.compile(r'pid (\d+),')

_apple_accelerator_cache = {'checked': None, 'accelerators': []}
_darwin_libc = None

PROC_PIDTBSDINFO = 3
PROC_PPID_ONLY = 6
CTL_KERN = 1
KERN_ARGMAX = 8
KERN_PROCARGS2 = 49
MNT_LOCAL = 0x00001000
MAXCOMLEN = 16
MFSTYPENAMELEN = 16
MAXPATHLEN = 1024


_facade = None


def _gl():
    if _facade is not None:
        return _facade
    name = __package__ + '.gpu_lease' if __package__ else 'gpu_lease'
    mod = sys.modules.get(name)
    return mod if mod is not None else sys.modules[__name__]


def id_key(value):
    return (0, int(value)) if value.isdigit() else (1, value)


def parse_id_list(raw):
    gl = _gl()
    ids = []
    for part in raw.split(','):
        gpu_id = part.strip()
        if not gpu_id:
            continue
        if gpu_id in ('.', '..') or not gl.ID_RE.fullmatch(gpu_id):
            raise gl.LeaseError('invalid GPU id: ' + gpu_id)
        ids.append(gpu_id)
    if len(ids) != len(set(ids)):
        raise gl.LeaseError('duplicate GPU id')
    return ids


def unique(items):
    seen = set()
    result = []
    for item in items:
        if item not in seen:
            seen.add(item)
            result.append(item)
    return result


def parse_nvidia_smi_l(text):
    return unique(NVIDIA_RE.findall(text or ''))


def parse_rocm_smi(text):
    ids = []
    for first, second in ROCM_RE.findall(text or ''):
        ids.append(first or second)
    ids = unique(ids)
    if ids:
        return ids
    lines = (text or '').splitlines()
    for index, line in enumerate(lines):
        if line.startswith('GPU') and 'Temp' in line:
            for row in lines[index + 1:]:
                stripped = row.strip()
                if not stripped or stripped.startswith('='):
                    break
                match = re.match(r'(\d+)\b', stripped)
                if not match:
                    break
                ids.append(match.group(1))
            break
    return unique(ids)


def parse_kfd_properties(text):
    props = {}
    for line in (text or '').splitlines():
        parts = line.split()
        if len(parts) >= 2:
            props[parts[0]] = parts[1]
    return props


def ids_from_kfd_nodes(nodes):
    """Return dense HIP ids in increasing KFD node order.

    A node is a GPU when simd_count is greater than zero. DRM render minors
    are not HIP indices: the only GPU node on a host can publish
    drm_render_minor 129 and still be HIP device 0. If any node omits
    simd_count, the mapping is incomplete and this returns no ids rather
    than renumbering the rest.
    """
    ids = []
    for _, text in sorted(nodes, key=lambda item: item[0]):
        props = parse_kfd_properties(text)
        raw = props.get('simd_count')
        if raw is None:
            return []
        try:
            simd_count = int(raw)
        except ValueError:
            return []
        if simd_count > 0:
            ids.append(str(len(ids)))
    return ids


def ids_from_kfd_sysfs(root=None):
    gl = _gl()
    root = Path(root) if root is not None else Path(gl.KFD_NODES)
    if not root.is_dir():
        return []
    try:
        entries = [entry for entry in root.iterdir() if entry.name.isdigit()]
    except OSError:
        return []
    nodes = []
    for entry in sorted(entries, key=lambda item: int(item.name)):
        try:
            text = (entry / 'properties').read_text()
        except OSError:
            return []
        nodes.append((int(entry.name), text))
    return ids_from_kfd_nodes(nodes)


def render_nodes_from_kfd_nodes(nodes):
    """Map dense HIP ids to DRM render minors from KFD topology."""
    render_nodes = {}
    gpu_id = 0
    for _, text in sorted(nodes, key=lambda item: item[0]):
        props = parse_kfd_properties(text)
        raw = props.get('simd_count')
        if raw is None:
            return {}
        try:
            simd_count = int(raw)
        except ValueError:
            return {}
        if simd_count <= 0:
            continue
        minor = props.get('drm_render_minor')
        if minor is not None and minor.isdigit():
            render_nodes[str(gpu_id)] = str(int(minor))
        gpu_id += 1
    return render_nodes


def render_nodes_from_kfd_sysfs(root=None):
    gl = _gl()
    root = Path(root) if root is not None else Path(gl.KFD_NODES)
    if not root.is_dir():
        return {}
    try:
        entries = [entry for entry in root.iterdir() if entry.name.isdigit()]
    except OSError:
        return {}
    nodes = []
    for entry in sorted(entries, key=lambda item: int(item.name)):
        try:
            text = (entry / 'properties').read_text()
        except OSError:
            return {}
        nodes.append((int(entry.name), text))
    return render_nodes_from_kfd_nodes(nodes)


def gpu_device_path(vendor, gpu_id):
    """Return the device node for a physical lease id, if it can be mapped."""
    gl = _gl()
    if vendor == 'nvidia' and gpu_id.isdigit():
        return '/dev/nvidia' + gpu_id
    if vendor == 'amd':
        minor = render_nodes_from_kfd_sysfs().get(gpu_id)
        if minor is not None:
            return '/dev/dri/renderD' + minor
    if vendor == 'apple':
        return apple_device_names(gl.apple_accelerators()).get(gpu_id)
    return None


def parse_ioreg_accelerators(text):
    """Return (registry id, user-client creator pids) per Metal accelerator.

    text is the plist from ioreg -l -r -c IOAccelerator -d 2 -a. Only
    services with a MetalPluginName are Metal devices. Their children are the
    user clients that processes opened on that GPU; IOUserClientCreator names
    the opening process as "pid N, name". An entry without an integer
    IORegistryEntryID makes the list incomplete, so this returns no devices
    rather than renumbering the rest.
    """
    if not text:
        return []
    try:
        entries = plistlib.loads(text.encode('utf-8'))
    except Exception:
        return []
    if not isinstance(entries, list):
        return []
    accelerators = []
    for entry in entries:
        if not isinstance(entry, dict) or not entry.get('MetalPluginName'):
            continue
        registry_id = entry.get('IORegistryEntryID')
        if type(registry_id) is not int or registry_id < 0:
            return []
        creators = set()
        children = entry.get('IORegistryEntryChildren')
        for child in children if isinstance(children, list) else ():
            creator = child.get('IOUserClientCreator') if isinstance(child, dict) else None
            match = IOUSERCLIENT_CREATOR_RE.match(creator) if isinstance(creator, str) else None
            if match is not None:
                creators.add(int(match.group(1)))
        accelerators.append((registry_id, creators))
    return accelerators


def apple_accelerators(refresh=False):
    """Metal accelerators and their user-client pids from ioreg.

    Normal callers reuse the snapshot for APPLE_CLIENT_POLL. Active route
    monitoring can refresh it to avoid reusing a pre-launch inventory result.
    """
    gl = _gl()
    cache = gl._apple_accelerator_cache
    now = time.monotonic()
    checked = cache['checked']
    if refresh or checked is None or now - checked >= gl.APPLE_CLIENT_POLL:
        cache['accelerators'] = parse_ioreg_accelerators(
            gl.run_tool(['ioreg', '-l', '-r', '-c', 'IOAccelerator', '-d', '2', '-a']))
        cache['checked'] = now
    return cache['accelerators']


def metal_device_name(registry_id):
    """The device token nextpnr's Metal backend logs: metal:<16 hex digits>."""
    return 'metal:%016x' % registry_id


def apple_device_names(accelerators):
    """Map lease ids to Metal device names when the mapping is certain.

    Metal numbers devices in MTLCopyAllDevices() order, which ioreg cannot
    reproduce for several GPUs. Every Apple silicon Mac has one, Metal device
    0, so only that case maps.
    """
    if len(accelerators) != 1:
        return {}
    return {'0': metal_device_name(accelerators[0][0])}


def apple_gpu_clients(refresh=False):
    """Map each Metal device name to the pids with a user client open on it."""
    gl = _gl()
    return {metal_device_name(registry_id): creators
            for registry_id, creators in gl.apple_accelerators(refresh=refresh)}


def darwin_libc():
    """libSystem through ctypes, loaded on first use on macOS only."""
    global _darwin_libc
    if _darwin_libc is None:
        import ctypes
        _darwin_libc = ctypes.CDLL(None, use_errno=True)
    return _darwin_libc


def darwin_bsdinfo(pid):
    """struct proc_bsdinfo for a live, non-zombie pid, or None."""
    import ctypes
    u32 = ctypes.c_uint32

    class ProcBsdInfo(ctypes.Structure):
        _fields_ = [
            ('pbi_flags', u32), ('pbi_status', u32), ('pbi_xstatus', u32),
            ('pbi_pid', u32), ('pbi_ppid', u32), ('pbi_uid', u32), ('pbi_gid', u32),
            ('pbi_ruid', u32), ('pbi_rgid', u32), ('pbi_svuid', u32), ('pbi_svgid', u32),
            ('rfu_1', u32), ('pbi_comm', ctypes.c_char * MAXCOMLEN),
            ('pbi_name', ctypes.c_char * (2 * MAXCOMLEN)), ('pbi_nfiles', u32),
            ('pbi_pgid', u32), ('pbi_pjobc', u32), ('e_tdev', u32), ('e_tpgid', u32),
            ('pbi_nice', ctypes.c_int32), ('pbi_start_tvsec', ctypes.c_uint64),
            ('pbi_start_tvusec', ctypes.c_uint64),
        ]

    if pid <= 0 or pid > 0x7fffffff:
        return None
    info = ProcBsdInfo()
    size = ctypes.sizeof(info)
    # proc_pidinfo fails with ESRCH for a zombie, as for a pid that is gone.
    filled = darwin_libc().proc_pidinfo(ctypes.c_int(pid), ctypes.c_int(PROC_PIDTBSDINFO),
                                        ctypes.c_uint64(0), ctypes.byref(info), ctypes.c_int(size))
    if filled != size or info.pbi_pid != pid:
        return None
    return info


def darwin_process_starttime(pid):
    """Start time in microseconds since the epoch as a digit string, or None."""
    info = darwin_bsdinfo(pid)
    if info is None:
        return None
    return '%d%06d' % (info.pbi_start_tvsec, info.pbi_start_tvusec)


def darwin_child_pids(pid):
    import ctypes
    libc = darwin_libc()
    count = 256
    while True:
        buffer = (ctypes.c_int * count)()
        filled = libc.proc_listpids(ctypes.c_uint32(PROC_PPID_ONLY), ctypes.c_uint32(pid),
                                    buffer, ctypes.c_int(ctypes.sizeof(buffer)))
        if filled <= 0:
            return []
        found = filled // ctypes.sizeof(ctypes.c_int)
        if found < count:
            return [child for child in buffer[:found] if child > 0]
        count *= 4


def darwin_process_args(pid):
    """argv of pid from sysctl KERN_PROCARGS2, or [] when it cannot be read."""
    import ctypes
    import struct
    libc = darwin_libc()
    argmax = ctypes.c_int(0)
    size = ctypes.c_size_t(ctypes.sizeof(argmax))
    mib = (ctypes.c_int * 2)(CTL_KERN, KERN_ARGMAX)
    if libc.sysctl(mib, 2, ctypes.byref(argmax), ctypes.byref(size), None, ctypes.c_size_t(0)) != 0:
        return []
    if argmax.value <= 0:
        return []
    buffer = ctypes.create_string_buffer(argmax.value)
    size = ctypes.c_size_t(argmax.value)
    mib = (ctypes.c_int * 3)(CTL_KERN, KERN_PROCARGS2, pid)
    if libc.sysctl(mib, 3, buffer, ctypes.byref(size), None, ctypes.c_size_t(0)) != 0:
        return []
    raw = buffer.raw[:size.value]
    if len(raw) < 4:
        return []
    argc = struct.unpack('=i', raw[:4])[0]
    # argc, the executable path, NUL padding, then argv strings.
    rest = raw[4:]
    end = rest.find(b'\0')
    if argc <= 0 or end < 0:
        return []
    parts = rest[end:].lstrip(b'\0').split(b'\0')
    return [part.decode('utf-8', errors='replace') for part in parts[:argc]]


def darwin_statfs(path):
    """(filesystem type name, MNT_LOCAL) for path from statfs(2), or None."""
    import ctypes
    u32 = ctypes.c_uint32
    u64 = ctypes.c_uint64

    class StatFs(ctypes.Structure):
        # The 64-bit inode layout, the only one on arm64 and the default since
        # macOS 10.6 on x86_64.
        _fields_ = [
            ('f_bsize', u32), ('f_iosize', ctypes.c_int32), ('f_blocks', u64),
            ('f_bfree', u64), ('f_bavail', u64), ('f_files', u64), ('f_ffree', u64),
            ('f_fsid', ctypes.c_int32 * 2), ('f_owner', u32), ('f_type', u32),
            ('f_flags', u32), ('f_fssubtype', u32),
            ('f_fstypename', ctypes.c_char * MFSTYPENAMELEN),
            ('f_mntonname', ctypes.c_char * MAXPATHLEN),
            ('f_mntfromname', ctypes.c_char * MAXPATHLEN),
            ('f_flags_ext', u32), ('f_reserved', u32 * 7),
        ]

    result = StatFs()
    try:
        encoded = os.fsencode(str(path))
    except (TypeError, ValueError):
        return None
    if darwin_libc().statfs(encoded, ctypes.byref(result)) != 0:
        return None
    name = result.f_fstypename.decode('utf-8', errors='replace')
    return name, bool(result.f_flags & MNT_LOCAL)


def process_tree_pids(root_pid, proc_root=None):
    """Yield root_pid and its live descendants.

    Linux reads procfs task children; macOS asks libproc for each pid's
    children. A test passes proc_root to read a fake procfs on either.
    """
    gl = _gl()
    darwin = proc_root is None and gl.DARWIN
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    pending = [int(root_pid)]
    visited = set()
    while pending:
        pid = pending.pop()
        if pid in visited:
            continue
        visited.add(pid)
        yield pid
        if darwin:
            pending.extend(darwin_child_pids(pid))
            continue
        tasks = proc_root / str(pid) / 'task'
        try:
            task_entries = list(tasks.iterdir())
        except OSError:
            continue
        for task in task_entries:
            try:
                children = (task / 'children').read_text().split()
            except OSError:
                continue
            pending.extend(int(child) for child in children if child.isdigit())


def process_cmdline(pid, proc_root=None):
    gl = _gl()
    if proc_root is None and gl.DARWIN:
        return ' '.join(darwin_process_args(pid))
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    try:
        return (proc_root / str(pid) / 'cmdline').read_bytes().replace(b'\0', b' ').decode(
            'utf-8', errors='replace')
    except OSError:
        return ''


def process_cmdline_args(pid, proc_root=None):
    gl = _gl()
    if proc_root is None and gl.DARWIN:
        return darwin_process_args(pid)
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    try:
        raw = (proc_root / str(pid) / 'cmdline').read_bytes()
    except OSError:
        return []
    return [part.decode('utf-8', errors='replace') for part in raw.split(b'\0') if part]


def process_tree_has_nextpnr(root_pid, proc_root=None):
    gl = _gl()
    return any('nextpnr-mistral' in gl.process_cmdline(pid, proc_root)
               for pid in gl.process_tree_pids(root_pid, proc_root))


def nextpnr_requires_gpu(args):
    if not any('nextpnr-mistral' in argument for argument in args):
        return False
    if any(argument in ('--help', '-h', '--version', '-V') for argument in args):
        return False
    for index, argument in enumerate(args):
        if argument in ('--gpu-device', '--gpu-devices', '--require-gpu'):
            return True
        if argument.startswith('--gpu-device=') or argument.startswith('--gpu-devices='):
            return True
        if argument == '--router' and index + 1 < len(args) and args[index + 1].lower() == 'gpu':
            return True
        if argument.startswith('--router=') and argument.split('=', 1)[1].lower() == 'gpu':
            return True
    return False


def process_tree_requires_gpu(root_pid, proc_root=None):
    gl = _gl()
    return any(nextpnr_requires_gpu(gl.process_cmdline_args(pid, proc_root))
               for pid in gl.process_tree_pids(root_pid, proc_root))


def process_tree_fd_targets(root_pid, proc_root=None):
    gl = _gl()
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    targets = set()
    for pid in gl.process_tree_pids(root_pid, proc_root):
        targets.update(process_fd_targets(pid, proc_root))
    return targets


def process_fd_targets(pid, proc_root=None):
    gl = _gl()
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    fd_dir = proc_root / str(pid) / 'fd'
    try:
        entries = list(fd_dir.iterdir())
    except OSError:
        return set()
    targets = set()
    for entry in entries:
        try:
            target = os.readlink(entry)
        except OSError:
            continue
        if target.endswith(' (deleted)'):
            target = target[:-10]
        targets.add(target)
    return targets


def process_tree_nextpnr_fd_targets(root_pid, proc_root=None):
    gl = _gl()
    proc_root = Path(proc_root) if proc_root is not None else gl.PROC_ROOT
    targets = set()
    for pid in gl.process_tree_pids(root_pid, proc_root):
        if 'nextpnr-mistral' in gl.process_cmdline(pid, proc_root):
            targets.update(process_fd_targets(pid, proc_root))
    return targets


def process_tree_uses_gpu(root_pid, vendor, device_nodes, proc_root=None,
                          refresh_apple_clients=False):
    """Check that nextpnr itself opened a leased hardware node.

    Metal has no device nodes. On Apple the evidence is a user client of the
    leased GPU whose creator is a nextpnr process in the tree.
    """
    gl = _gl()
    if device_nodes is None:
        expected_nodes = []
    elif isinstance(device_nodes, str):
        expected_nodes = [device_nodes]
    else:
        expected_nodes = list(device_nodes)
    mapped_nodes = {node for node in expected_nodes if isinstance(node, str)}
    first_node = expected_nodes[0] if expected_nodes else None
    if vendor == 'apple':
        nextpnr_pids = {pid for pid in gl.process_tree_pids(root_pid, proc_root)
                        if 'nextpnr-mistral' in gl.process_cmdline(pid, proc_root)}
        if not nextpnr_pids:
            return False
        return any(creators & nextpnr_pids
                   for device, creators in gl.apple_gpu_clients(
                       refresh=refresh_apple_clients).items()
                   if first_node is None or device in mapped_nodes)
    targets = process_tree_nextpnr_fd_targets(root_pid, proc_root)
    if vendor == 'amd':
        render_nodes = {target for target in targets
                        if re.fullmatch(r'/dev/dri/renderD\d+', target)}
        return '/dev/kfd' in targets and bool(render_nodes) and (
            first_node is None or bool(render_nodes & mapped_nodes))
    if vendor == 'nvidia':
        return bool(mapped_nodes & targets)
    return False


def run_tool(argv):
    try:
        completed = subprocess.run(argv, check=False, capture_output=True, text=True, timeout=10)
    except (OSError, subprocess.SubprocessError):
        return ''
    if completed.returncode != 0:
        return ''
    return completed.stdout


def detect_nvidia_ids():
    gl = _gl()
    return parse_nvidia_smi_l(gl.run_tool(['nvidia-smi', '-L']))


def detect_amd_ids():
    gl = _gl()
    for argv in (['rocm-smi', '--showid'], ['rocm-smi']):
        ids = parse_rocm_smi(gl.run_tool(argv))
        if ids:
            return ids
    return ids_from_kfd_sysfs()


def detect_apple_ids():
    gl = _gl()
    return list(apple_device_names(gl.apple_accelerators()))


def owner_cap():
    gl = _gl()
    raw = os.environ.get('GPU_LEASE_MAX_PER_OWNER')
    if raw is None or raw.strip() == '':
        return None
    if not raw.strip().isdigit() or int(raw.strip()) < 1:
        raise gl.LeaseError('GPU_LEASE_MAX_PER_OWNER must be a positive integer')
    return int(raw.strip())


def job_slot_cap():
    gl = _gl()
    raw = os.environ.get('GPU_LEASE_MAX_JOBS_PER_OWNER')
    if raw is None or raw.strip() == '':
        return gl.DEFAULT_JOB_SLOTS
    value = raw.strip()
    if (not re.fullmatch(r'[0-9]{1,3}', value)) or not 1 <= int(value) <= gl.MAX_JOB_SLOTS:
        raise gl.LeaseError('GPU_LEASE_MAX_JOBS_PER_OWNER must be an integer from 1 to %d' % gl.MAX_JOB_SLOTS)
    return int(value)


def resolve_inventory():
    gl = _gl()
    vendor = os.environ.get('GPU_LEASE_VENDOR', '').strip().lower() or None
    if vendor is not None and vendor not in VENDORS:
        raise gl.LeaseError('GPU_LEASE_VENDOR must be amd, nvidia or apple')
    raw_ids = os.environ.get('GPU_LEASE_IDS')
    if raw_ids is not None and raw_ids.strip() != '':
        ids = parse_id_list(raw_ids)
        if not ids:
            raise gl.LeaseError('GPU_LEASE_IDS did not contain a GPU id')
        if vendor is None:
            if gl.detect_nvidia_ids():
                vendor = 'nvidia'
            elif gl.detect_amd_ids():
                vendor = 'amd'
            elif gl.detect_apple_ids():
                vendor = 'apple'
            else:
                raise gl.LeaseError('set GPU_LEASE_VENDOR when GPU ids are overridden and no GPU vendor is detectable')
        return vendor, sorted(ids, key=id_key)
    if vendor == 'nvidia':
        ids = gl.detect_nvidia_ids()
    elif vendor == 'amd':
        ids = gl.detect_amd_ids()
    elif vendor == 'apple':
        ids = gl.detect_apple_ids()
    else:
        ids = gl.detect_nvidia_ids()
        vendor = 'nvidia' if ids else None
        if not ids:
            ids = gl.detect_amd_ids()
            vendor = 'amd' if ids else None
        if not ids:
            ids = gl.detect_apple_ids()
            vendor = 'apple' if ids else None
    if not ids:
        raise gl.LeaseError('no GPUs detected; set GPU_LEASE_IDS and GPU_LEASE_VENDOR')
    return vendor, sorted(ids, key=id_key)


def vendor_mask_variable(vendor):
    """The visibility mask a grant sets, or None for Metal, which has none."""
    if vendor == 'apple':
        return None
    return 'ROCR_VISIBLE_DEVICES' if vendor == 'amd' else 'CUDA_VISIBLE_DEVICES'


def process_starttime(pid):
    """Process start identity as a digit string, or None when pid is gone or a zombie.

    Linux: boot-relative start ticks from /proc. macOS: start time in
    microseconds from libproc.
    """
    gl = _gl()
    if gl.DARWIN:
        return darwin_process_starttime(pid)
    try:
        raw = Path('/proc/' + str(pid) + '/stat').read_text()
    except OSError:
        return None
    right = raw.rfind(')')
    if right < 0:
        return None
    fields = raw[right + 2:].split()
    if len(fields) < 20 or fields[0] == 'Z':
        return None
    return fields[19]
