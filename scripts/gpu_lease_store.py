"""Lock-file, filesystem, ticket queue, and status snapshot store for gpu_lease."""
import errno
import fcntl
import json
import os
from pathlib import Path
import re
import socket
import stat
import sys
import time

DEFAULT_LEASE_DIR = '/var/tmp/gpu-leases'
POLL_INITIAL = 0.05
POLL_MAX = 0.5
METADATA_LIMIT = 65536
QUEUE = 'queue'
# Phase tickets of yielding owners wait here and are served only after every
# runnable ticket in QUEUE. gpu-run without --phase-lease never reads it.
YIELD_QUEUE = 'yield-queue'

PRIVATE_DIR_MODE = 0o700
PRIVATE_FILE_MODE = 0o600
REMOTE_FILESYSTEMS = frozenset({
    '9p', 'afs', 'ceph', 'cifs', 'davfs', 'fuse.davfs', 'fuse.rclone', 'fuse.sshfs',
    'gfs2', 'glusterfs', 'gpfs', 'lustre', 'ncpfs', 'nfs', 'nfs3', 'nfs4', 'ocfs2',
    'panfs', 'smb', 'smb3', 'smbfs', 'sshfs',
})
SECRET_ARGUMENT = re.compile(
    r'(?i)(^|[^a-z0-9])(pass(word|wd)?|passwd|secret|token|api[-_]?key|'
    r'credential|authorization|auth[-_]?key)([^a-z0-9]|$)'
)
URL_USERINFO = re.compile(r'(?i)^([a-z][a-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@')
COMMAND_ARGUMENT_LIMIT = 256
COMMAND_ARGUMENT_COUNT = 32


_facade = None


def _gl():
    if _facade is not None:
        return _facade
    name = __package__ + '.gpu_lease' if __package__ else 'gpu_lease'
    mod = sys.modules.get(name)
    return mod if mod is not None else sys.modules[__name__]


def mode_of(path):
    return stat.S_IMODE(os.stat(path).st_mode)


def restrict_path(path, mode):
    gl = _gl()
    try:
        os.chmod(path, mode)
        current = mode_of(path)
    except OSError as error:
        raise gl.LeaseError('cannot restrict %s: %s' % (path, error.strerror)) from error
    if current & 0o077:
        raise gl.LeaseError('%s is accessible to other users' % path)


def open_private(path):
    """Open a lock file that CMD and its children must not inherit."""
    gl = _gl()
    old = os.umask(0o077)
    try:
        fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_CLOEXEC, gl.PRIVATE_FILE_MODE)
    finally:
        os.umask(old)
    try:
        os.fchmod(fd, gl.PRIVATE_FILE_MODE)
        current = stat.S_IMODE(os.fstat(fd).st_mode)
    except OSError as error:
        os.close(fd)
        raise gl.LeaseError('cannot restrict %s: %s' % (path, error.strerror)) from error
    if current & 0o077:
        os.close(fd)
        raise gl.LeaseError('%s is accessible to other users' % path)
    return fd


def unescape_mount(value):
    return re.sub(r'\\([0-7]{3})', lambda match: chr(int(match.group(1), 8)), value)


def read_mounts():
    try:
        return Path('/proc/self/mounts').read_text()
    except OSError:
        return None


def mount_fstype(path, mounts_text):
    """Longest mountpoint match, or None when the table does not cover path."""
    try:
        resolved = os.path.realpath(path)
    except OSError:
        return None
    resolved_key = resolved.rstrip('/') or '/'
    best = None
    best_len = -1
    for line in (mounts_text or '').splitlines():
        parts = line.split()
        if len(parts) < 3:
            continue
        mount = unescape_mount(parts[1])
        if not mount.startswith('/'):
            continue
        mount_key = mount.rstrip('/') or '/'
        # The root mount is a prefix of every path, but "/" + "/" is "//".
        if mount_key == '/':
            matched = resolved_key.startswith('/')
        else:
            matched = resolved_key == mount_key or resolved_key.startswith(mount_key + '/')
        if matched and len(mount_key) > best_len:
            best = parts[2]
            best_len = len(mount_key)
    return best


def existing_ancestor(path):
    path = Path(path)
    while not path.exists():
        parent = path.parent
        if parent == path:
            break
        path = parent
    return path


def assert_local_filesystem(path, mounts_text=None):
    """Best-effort rejection of a lease directory on a network mount.

    An unreadable mount table does not block a lease: the check is only as
    strong as /proc/self/mounts. Unknown filesystem types are allowed. macOS
    has no mount table file; statfs(2) reports the filesystem holding the
    directory, and one the kernel does not mark local (MNT_LOCAL) is refused.
    """
    gl = _gl()
    if mounts_text is None and gl.DARWIN:
        found = gl.darwin_statfs(existing_ancestor(path))
        if found is None:
            return
        fstype, local = found
        if not local or fstype in gl.REMOTE_FILESYSTEMS:
            raise gl.LeaseError('%s is on %s, which is not a local filesystem' % (path, fstype))
        return
    if mounts_text is None:
        mounts_text = gl.read_mounts()
    if mounts_text is None:
        return
    fstype = mount_fstype(existing_ancestor(path), mounts_text)
    if fstype is None:
        return
    names = {fstype, fstype.split('.')[-1]}
    if names & gl.REMOTE_FILESYSTEMS:
        raise gl.LeaseError('%s is on %s, which is not a local filesystem' % (path, fstype))


def redact_command(command):
    """Drop secret-shaped arguments and bound what lease files retain."""
    gl = _gl()
    result = []
    redact_next = False
    for index, arg in enumerate(command):
        if len(result) >= gl.COMMAND_ARGUMENT_COUNT:
            result.append('...')
            break
        text = arg if isinstance(arg, str) else str(arg)
        if redact_next:
            result.append('[redacted]')
            redact_next = False
            continue
        text = URL_USERINFO.sub(r'\1[redacted]@', text)
        if index > 0:
            name, separator, _value = text.partition('=')
            if separator and SECRET_ARGUMENT.search(name):
                result.append(name + '=[redacted]')
                continue
            if SECRET_ARGUMENT.search(text):
                if len(text) > gl.COMMAND_ARGUMENT_LIMIT:
                    text = text[:gl.COMMAND_ARGUMENT_LIMIT] + '...'
                result.append(text)
                redact_next = True
                continue
        if len(text) > gl.COMMAND_ARGUMENT_LIMIT:
            text = text[:gl.COMMAND_ARGUMENT_LIMIT] + '...'
        result.append(text)
    return result


def create_private_dir(directory):
    gl = _gl()
    old = os.umask(0o077)
    try:
        try:
            directory.mkdir(mode=gl.PRIVATE_DIR_MODE)
            return True
        except FileExistsError:
            return False
    finally:
        os.umask(old)


def ensure_private_subdir(path):
    """Create or tighten one private directory inside a prepared lease directory."""
    gl = _gl()
    path = Path(path)
    if not path.exists():
        create_private_dir(path)
    if not path.is_dir():
        raise gl.LeaseError(str(path) + ' is not a directory')
    restrict_path(path, gl.PRIVATE_DIR_MODE)
    return path


def ensure_lease_dir(path):
    gl = _gl()
    path = Path(path)
    assert_local_filesystem(path)
    if path.exists() and not path.is_dir():
        raise gl.LeaseError(str(path) + ' is not a directory')
    if not path.exists():
        create_private_dir(path)
    if not path.is_dir():
        raise gl.LeaseError(str(path) + ' is not a directory')
    restrict_path(path, gl.PRIVATE_DIR_MODE)
    ensure_private_subdir(path / gl.QUEUE)
    return path


def lease_path(directory, gpu_id):
    gl = _gl()
    if gpu_id in ('.', '..') or not gl.ID_RE.fullmatch(gpu_id):
        raise gl.LeaseError('invalid GPU id: ' + gpu_id)
    return Path(directory) / ('gpu-' + gpu_id + '.lock')


def read_fd_json(fd):
    gl = _gl()
    try:
        os.lseek(fd, 0, os.SEEK_SET)
        raw = os.read(fd, gl.METADATA_LIMIT + 1)
    except OSError:
        return None
    if not raw or len(raw) > gl.METADATA_LIMIT:
        return None
    try:
        value = json.loads(raw.decode())
    except (UnicodeError, json.JSONDecodeError):
        return None
    return value if isinstance(value, dict) else None


def write_fd_json(fd, payload):
    gl = _gl()
    data = (json.dumps(payload, sort_keys=True) + '\n').encode()
    os.ftruncate(fd, 0)
    os.lseek(fd, 0, os.SEEK_SET)
    view = data
    while view:
        written = os.write(fd, view)
        if written <= 0:
            raise gl.LeaseError('failed to write lease metadata')
        view = view[written:]


def read_json(path):
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    except OSError:
        return None
    try:
        return read_fd_json(fd)
    finally:
        os.close(fd)


def write_atomic(path, payload):
    gl = _gl()
    path = Path(path)
    data = (json.dumps(payload, sort_keys=True) + '\n').encode()
    temporary = path.with_name('.' + path.name + '.' + str(os.getpid()) + '.tmp')
    old = os.umask(0o077)
    try:
        fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC,
                     gl.PRIVATE_FILE_MODE)
    finally:
        os.umask(old)
    try:
        view = data
        while view:
            written = os.write(fd, view)
            if written <= 0:
                raise gl.LeaseError('failed to write ' + path.name)
            view = view[written:]
        os.fchmod(fd, gl.PRIVATE_FILE_MODE)
    except Exception:
        os.close(fd)
        os.unlink(temporary)
        raise
    os.close(fd)
    try:
        os.replace(temporary, path)
    except Exception:
        os.unlink(temporary)
        raise
    restrict_path(path, gl.PRIVATE_FILE_MODE)


def quiet_unlink(path):
    try:
        os.unlink(path)
    except FileNotFoundError:
        pass
    except OSError:
        pass


def release(chosen):
    for _, fd in chosen:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        except OSError:
            pass
        try:
            os.close(fd)
        except OSError:
            pass


def try_lock(fd):
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        return True
    except OSError as error:
        if error.errno in (errno.EAGAIN, errno.EWOULDBLOCK):
            return False
        raise


def read_holder(directory, gpu_id):
    """Return metadata when the GPU flock is held, else None.

    A brief probe lock is released before returning. Callers that already
    hold the GPU must not probe it: a second open in this process does not
    share the flock.
    """
    path = lease_path(directory, gpu_id)
    try:
        fd = os.open(path, os.O_RDWR | os.O_NOFOLLOW)
    except FileNotFoundError:
        return None
    except OSError:
        return None
    try:
        if try_lock(fd):
            fcntl.flock(fd, fcntl.LOCK_UN)
            return None
        return read_fd_json(fd) or {'_held': True}
    finally:
        os.close(fd)


def held_by_owner(directory, ids, owner, skip):
    gl = _gl()
    # Owner limits apply across every GPU leased through this shared
    # directory, including lock files created under other inventories.
    inventory = set(ids)
    for path in Path(directory).glob('gpu-*.lock'):
        gpu_id = path.name[len('gpu-'):-len('.lock')]
        if gl.ID_RE.fullmatch(gpu_id):
            inventory.add(gpu_id)
    count = 0
    for gpu_id in inventory:
        if gpu_id in skip:
            continue
        meta = read_holder(directory, gpu_id)
        if meta and meta.get('owner') == owner:
            count += 1
    return count


def lock_gpus(directory, ids, count):
    chosen = []
    try:
        for gpu_id in ids:
            fd = open_private(lease_path(directory, gpu_id))
            try:
                locked = try_lock(fd)
            except Exception:
                os.close(fd)
                raise
            if not locked:
                os.close(fd)
                continue
            chosen.append((gpu_id, fd))
            if len(chosen) == count:
                return chosen
    except Exception:
        release(chosen)
        raise
    release(chosen)
    return None


def with_state_lock(directory, function):
    fd = open_private(Path(directory) / 'state.lock')
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        return function()
    finally:
        os.close(fd)


def valid_ticket(ticket):
    if not isinstance(ticket, dict):
        return False
    number = ticket.get('ticket')
    gpus = ticket.get('gpus')
    pid = ticket.get('pid')
    if type(number) is not int or number < 1:
        return False
    if type(gpus) is not int or gpus < 1:
        return False
    if type(pid) is not int or pid <= 0:
        return False
    if not isinstance(ticket.get('owner'), str) or not isinstance(ticket.get('host'), str):
        return False
    return True


def ticket_live(ticket):
    gl = _gl()
    if not valid_ticket(ticket):
        return False
    if ticket['host'] != socket.gethostname():
        return True
    expected = ticket.get('starttime')
    if not isinstance(expected, str) or not expected.isdigit():
        return False
    identity = gl.process_starttime(ticket['pid'])
    if identity is None:
        return False
    return str(expected) == identity


def iter_tickets(directory, queue_name=QUEUE):
    queue = Path(directory) / queue_name
    if not queue.is_dir():
        return []
    found = []
    try:
        paths = list(queue.glob('[0-9]*.json'))
    except OSError:
        return []
    for path in paths:
        data = read_json(path)
        if ticket_live(data):
            found.append(data)
    found.sort(key=lambda item: item['ticket'])
    return found


def next_seq(directory):
    gl = _gl()
    path = Path(directory) / 'queue.seq'
    try:
        current = int(path.read_text().strip())
    except (OSError, ValueError):
        current = 0
    highest = current
    for queue_name in (gl.QUEUE, gl.YIELD_QUEUE):
        queue = Path(directory) / queue_name
        if queue.is_dir():
            for entry in queue.glob('[0-9]*.json'):
                try:
                    highest = max(highest, int(entry.stem))
                except ValueError:
                    pass
    seq = highest + 1
    old = os.umask(0o077)
    try:
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW | os.O_CLOEXEC,
                     gl.PRIVATE_FILE_MODE)
    finally:
        os.umask(old)
    try:
        os.write(fd, (str(seq) + '\n').encode())
        os.fchmod(fd, gl.PRIVATE_FILE_MODE)
    finally:
        os.close(fd)
    restrict_path(path, gl.PRIVATE_FILE_MODE)
    return seq


def ticket_cap(ticket):
    """Cap recorded for this waiter, or None when that waiter was uncapped."""
    cap = ticket.get('cap') if isinstance(ticket, dict) else None
    if type(cap) is int and cap >= 1:
        return cap
    return None


def enqueue(directory, owner, label, gpus, eligible_ids, vendor, command, cap, queue_name=QUEUE):
    gl = _gl()

    def operation():
        seq = next_seq(directory)
        now = time.time()
        pid = os.getpid()
        starttime = gl.process_starttime(pid)
        if starttime is None:
            raise gl.LeaseError('cannot read the current process start time')
        ticket = {
            'ticket': seq,
            'owner': owner,
            'label': label,
            'pid': pid,
            'host': socket.gethostname(),
            'gpus': gpus,
            'eligible_ids': list(eligible_ids),
            'vendor': vendor,
            'vendor_mask': gl.vendor_mask_variable(vendor),
            'cap': cap,
            'enqueued': gl.iso(now),
            'enqueued_unix': now,
            'starttime': starttime,
            'command': redact_command(command),
        }
        path = Path(directory) / queue_name / ('%08d.json' % seq)
        write_atomic(path, ticket)
        return path, ticket
    return with_state_lock(directory, operation)


def ticket_blocked_by_own_cap(directory, ids, ticket):
    cap = ticket_cap(ticket)
    if cap is None:
        return False
    return held_by_owner(directory, ids, ticket['owner'], ()) + ticket['gpus'] > cap


def ticket_eligible_ids(ticket, vendor, fallback_ids):
    """Return recorded eligibility, conservatively falling back for old tickets."""
    gl = _gl()
    eligible = ticket.get('eligible_ids')
    if ticket.get('vendor') != vendor or ticket.get('vendor_mask') != gl.vendor_mask_variable(vendor):
        return list(fallback_ids)
    if not isinstance(eligible, list) or not eligible or not all(
            isinstance(gpu_id, str) and gl.ID_RE.fullmatch(gpu_id) for gpu_id in eligible):
        return list(fallback_ids)
    if len(eligible) != len(set(eligible)):
        return list(fallback_ids)
    return eligible


def known_gpu_ids(directory, requested_ids, tickets):
    """Return ids known to this lease directory for owner-cap checks."""
    gl = _gl()
    known = set(requested_ids)
    for ticket in tickets:
        eligible = ticket.get('eligible_ids')
        if isinstance(eligible, list):
            known.update(gpu_id for gpu_id in eligible
                         if isinstance(gpu_id, str) and gl.ID_RE.fullmatch(gpu_id))
    try:
        for path in Path(directory).glob('gpu-*.lock'):
            gpu_id = path.name[len('gpu-'):-len('.lock')]
            if gl.ID_RE.fullmatch(gpu_id):
                known.add(gpu_id)
    except OSError:
        pass
    return sorted(known, key=gl.id_key)


def earlier_ticket_gpu_ids(directory, tickets, ids, vendor, ticket):
    """Reserve eligible GPUs for earlier tickets that are not cap-blocked."""
    own_ticket = ticket.get('ticket') if ticket is not None else None
    cap_ids = known_gpu_ids(directory, ids, tickets)
    reserved = set()
    for earlier in tickets:
        if own_ticket is not None and earlier['ticket'] >= own_ticket:
            break
        if ticket_blocked_by_own_cap(directory, cap_ids, earlier):
            continue
        reserved.update(ticket_eligible_ids(earlier, vendor, ids))
    return reserved


def attempt(directory, ids, count, vendor, owner, label, command, cap, ticket_path, ticket,
            queue_name=QUEUE):
    gl = _gl()

    def operation():
        tickets = iter_tickets(directory, queue_name)
        if ticket is not None and not any(item['ticket'] == ticket['ticket'] for item in tickets):
            return None
        reserved = earlier_ticket_gpu_ids(directory, tickets, ids, vendor, ticket)
        if queue_name == gl.YIELD_QUEUE:
            # Every runnable main-queue ticket is served first, whatever its
            # number, so a yielding phase takes only GPUs none of them can use.
            # A main-queue waiter that needs more GPUs than are free keeps its
            # reservation, as it does against later main-queue tickets;
            # otherwise phases taking each GPU as it frees could starve it.
            reserved |= earlier_ticket_gpu_ids(directory, iter_tickets(directory), ids, vendor, None)
        available_ids = [gpu_id for gpu_id in ids if gpu_id not in reserved]
        if len(available_ids) < count:
            return None
        chosen = lock_gpus(directory, available_ids, count)
        if chosen is None:
            return None
        try:
            skip = {gpu_id for gpu_id, _ in chosen}
            cap_ids = known_gpu_ids(directory, ids, tickets)
            if cap is not None and held_by_owner(directory, cap_ids, owner, skip) + count > cap:
                release(chosen)
                return None
            now = time.time()
            for gpu_id, fd in chosen:
                write_fd_json(fd, {
                    'command': redact_command(command),
                    'gpu': gpu_id,
                    'host': socket.gethostname(),
                    'label': label,
                    'owner': owner,
                    'pid': os.getpid(),
                    'start': gl.iso(now),
                    'start_unix': now,
                })
            if ticket_path is not None:
                try:
                    os.unlink(ticket_path)
                except FileNotFoundError:
                    pass
            return chosen
        except Exception:
            release(chosen)
            raise
    return with_state_lock(directory, operation)


def acquire(directory, ids, count, vendor, owner, label, command, cap, wait, timeout,
            queue_name=QUEUE, pause=None):
    """Lock count GPUs, waiting in queue_name when wait is set.

    pause(delay), when given, replaces the sleep between attempts and returns
    True to stop waiting; acquire() then returns None.
    """
    gl = _gl()
    ticket_path = None
    ticket = None
    got = None
    deadline = None if timeout is None else time.monotonic() + timeout
    try:
        if wait:
            ticket_path, ticket = enqueue(directory, owner, label, count, ids, vendor,
                                          command, cap, queue_name)
        backoff = gl.POLL_INITIAL
        while True:
            got = attempt(directory, ids, count, vendor, owner, label, command, cap,
                          ticket_path, ticket, queue_name)
            if got is not None:
                return got
            if not wait:
                return None
            if deadline is not None and time.monotonic() >= deadline:
                return None
            delay = min(backoff, gl.POLL_MAX)
            if deadline is not None:
                delay = min(delay, max(0.0, deadline - time.monotonic()))
            if pause is not None:
                if pause(delay):
                    return None
            elif delay > 0:
                time.sleep(delay)
            backoff = min(backoff * 2, gl.POLL_MAX)
    finally:
        if ticket_path is not None and got is None:
            quiet_unlink(ticket_path)


def string_list(value):
    if isinstance(value, list) and all(isinstance(part, str) for part in value):
        return value
    return None


def public_held(gpu_id, meta):
    start = meta.get('start_unix')
    age = None
    if type(start) in (int, float):
        age = max(0, int(time.time() - start))
    return {
        'id': gpu_id,
        'state': 'held',
        'owner': meta.get('owner') if isinstance(meta.get('owner'), str) else None,
        'label': meta.get('label') if isinstance(meta.get('label'), str) else None,
        'pid': meta.get('pid') if type(meta.get('pid')) is int else None,
        'host': meta.get('host') if isinstance(meta.get('host'), str) else None,
        'start': meta.get('start') if isinstance(meta.get('start'), str) else None,
        'age_seconds': age,
        'command': string_list(meta.get('command')),
    }


def public_ticket(ticket):
    gl = _gl()
    start = ticket.get('enqueued_unix')
    age = 0
    if type(start) in (int, float):
        age = max(0, int(time.time() - start))
    eligible = ticket.get('eligible_ids')
    if not isinstance(eligible, list) or not all(
            isinstance(gpu_id, str) and gl.ID_RE.fullmatch(gpu_id) for gpu_id in eligible):
        eligible = None
    return {
        'ticket': ticket['ticket'],
        'owner': ticket['owner'],
        'label': ticket.get('label') if isinstance(ticket.get('label'), str) else '',
        'pid': ticket['pid'],
        'owner_pid': ticket['pid'],
        'host': ticket['host'],
        'gpus': ticket['gpus'],
        'eligible_ids': eligible,
        'vendor': ticket.get('vendor') if isinstance(ticket.get('vendor'), str) else None,
        'vendor_mask': ticket.get('vendor_mask') if isinstance(ticket.get('vendor_mask'), str) else None,
        'enqueued': ticket.get('enqueued') if isinstance(ticket.get('enqueued'), str) else None,
        'age_seconds': age,
        'command': string_list(ticket.get('command')) or [],
    }


def read_lease_state(directory, ids):
    """Holders of ids and both queues, read as one snapshot under the state lock.

    attempt() takes a GPU flock and writes its metadata while it holds the
    state lock, so an unlocked reader could see a held GPU with no owner, or
    the previous holder's. Probing under the state lock also keeps the
    probe's brief flock from making a concurrent attempt skip that GPU.
    """
    gl = _gl()

    def operation():
        gpus = []
        for gpu_id in ids:
            meta = read_holder(directory, gpu_id)
            gpus.append({'id': gpu_id, 'state': 'free'} if meta is None
                        else public_held(gpu_id, meta))
        queue = [public_ticket(ticket) for ticket in iter_tickets(directory)]
        # Yielding phase requests are served after the main queue, so list them last.
        queue.extend(dict(public_ticket(ticket), yields=True)
                     for ticket in iter_tickets(directory, gl.YIELD_QUEUE))
        return gpus, queue
    return with_state_lock(directory, operation)


def report(directory, vendor, ids):
    directory = Path(directory)
    if directory.is_dir():
        gpus, queue = read_lease_state(directory, ids)
    else:
        gpus, queue = [{'id': gpu_id, 'state': 'free'} for gpu_id in ids], []
    payload = {'lease_dir': str(directory), 'vendor': vendor, 'gpus': gpus, 'queue': queue}
    jobs = job_report(directory) if directory.is_dir() else None
    if jobs is not None:
        payload['jobs'] = jobs
    return payload


def job_report(directory):
    """Phase-lease jobs in a job slot or waiting for one, or None if none ever ran."""
    root = Path(directory) / 'jobs'
    if not root.is_dir():
        return None
    try:
        slot_directories = sorted(entry for entry in root.iterdir() if entry.is_dir())
    except OSError:
        return []
    jobs = []
    for slot_directory in slot_directories:
        # Each slot directory has its own state lock, which acquire() holds
        # while it takes a slot and writes that slot's metadata.
        jobs.extend(with_state_lock(slot_directory,
                                    lambda slot_directory=slot_directory: slot_jobs(slot_directory)))
    return jobs


def slot_jobs(slot_directory):
    """Running and waiting phase-lease jobs of one slot directory."""
    gl = _gl()
    jobs = []
    slot_ids = []
    for path in slot_directory.glob('gpu-*.lock'):
        slot_id = path.name[len('gpu-'):-len('.lock')]
        if gl.ID_RE.fullmatch(slot_id):
            slot_ids.append(slot_id)
    for slot_id in sorted(slot_ids, key=gl.id_key):
        meta = read_holder(slot_directory, slot_id)
        if meta is not None:
            job = public_held(slot_id, meta)
            job['slot'] = job.pop('id')
            job['state'] = 'running'
            jobs.append(job)
    for ticket in iter_tickets(slot_directory):
        waiting = public_ticket(ticket)
        jobs.append({'state': 'waiting', 'ticket': waiting['ticket'], 'owner': waiting['owner'],
                     'label': waiting['label'], 'pid': waiting['pid'], 'host': waiting['host'],
                     'age_seconds': waiting['age_seconds'], 'command': waiting['command']})
    return jobs
