"""Command execution, GPU route verification, and phase-lease broker for gpu_lease."""
import fcntl
import hashlib
import os
from pathlib import Path
import re
import select
import selectors
import signal
import socket
import sys
import time

GPU_MONITOR_INTERVAL = 0.05
# No owner yields (Deano, 10 Dec 2026). The yield queue stays so a leftover
# ticket cannot block a whole-command lease; the default set is empty.
YIELDING_OWNERS = frozenset()
PHASE_REQUEST_LIMIT = 256
PHASE_REPLY_TIMEOUT = 5.0
ACQUIRE_RE = re.compile(r'ACQUIRE ([0-9]+)\Z')

GPU_BACKEND_READY_RE = re.compile(rb'\bbackend\s+(hip|cuda|metal):([^\s:]*)[^\n]*\bready\b', re.I)
EXPECTED_BACKEND = {'amd': 'hip', 'nvidia': 'cuda', 'apple': 'metal'}
GPU_CPU_FALLBACK_MARKERS = (
    b'falling back to the cpu reference backend',
    b'backend cpu-reference',
)


_facade = None


def _gl():
    if _facade is not None:
        return _facade
    name = __package__ + '.gpu_lease' if __package__ else 'gpu_lease'
    mod = sys.modules.get(name)
    return mod if mod is not None else sys.modules[__name__]


def child_env(vendor, ids, device_node=None):
    env = os.environ.copy()
    joined = ','.join(ids)
    for key in ('HIP_VISIBLE_DEVICES', 'ROCR_VISIBLE_DEVICES', 'CUDA_VISIBLE_DEVICES', 'CUDA_DEVICE_ORDER'):
        env.pop(key, None)
    env['FES_GPU_IDS'] = joined
    env['GPU_RUN_DEVICE'] = '0'
    env['GPU_RUN_EXPECTED_DEVICE'] = device_node or ('%s:%s' % (vendor, ids[0]))
    env['NEXTPNR_REQUIRE_GPU'] = '1'
    if vendor == 'amd':
        env['ROCR_VISIBLE_DEVICES'] = joined
    elif vendor == 'apple':
        # Metal cannot hide devices, so nothing is renumbered: nextpnr
        # selects the physical leased id itself.
        env['GPU_RUN_DEVICE'] = ids[0]
    else:
        env['CUDA_VISIBLE_DEVICES'] = joined
        # Granted ids are nvidia-smi indices, which follow PCI bus order. CUDA's
        # default order is fastest first, under which the mask selects another
        # GPU on a box whose fastest device is not at the lowest bus address.
        env['CUDA_DEVICE_ORDER'] = 'PCI_BUS_ID'
    return env


def exec_command(chosen, command, env):
    """Replace the forked child. Never returns."""
    signal.signal(signal.SIGINT, signal.SIG_DFL)
    for _, fd in chosen:
        try:
            os.close(fd)
        except OSError:
            pass
    try:
        os.execvpe(command[0], command, env)
    except OSError as error:
        message = 'gpu-run: exec %s: %s\n' % (command[0], error.strerror or 'failed')
        try:
            os.write(2, message.encode())
        except OSError:
            pass
        os._exit(127)
    os._exit(127)


class GpuRouteOutput:
    """Track nextpnr backend evidence while forwarding output unchanged."""

    def __init__(self, vendor):
        self.expected_backend = EXPECTED_BACKEND.get(vendor, 'cuda')
        self.tail = b''
        self.backend = None
        # The first field after the backend name. Metal logs its registry id
        # there, which names the GPU the backend initialised.
        self.device = None
        self.cpu_fallback = False

    def consume(self, chunk):
        combined = self.tail + chunk.lower()
        if any(marker in combined for marker in GPU_CPU_FALLBACK_MARKERS):
            self.cpu_fallback = True
        if self.backend is None:
            match = GPU_BACKEND_READY_RE.search(combined)
            if match is not None:
                self.backend = match.group(1).decode('ascii').lower()
                self.device = match.group(2).decode('ascii', errors='replace').lower()
        self.tail = combined[-8192:]


def drain_route_output(selector, evidence):
    for key, _mask in selector.select(0):
        fd = key.fd
        target_fd = key.data
        while True:
            try:
                chunk = os.read(fd, 65536)
            except BlockingIOError:
                break
            except OSError:
                chunk = b''
            if not chunk:
                selector.unregister(fd)
                os.close(fd)
                break
            evidence.consume(chunk)
            view = memoryview(chunk)
            while view:
                try:
                    written = os.write(target_fd, view)
                except OSError:
                    break
                if written <= 0:
                    break
                view = view[written:]


def execute(vendor, chosen, command):
    """Run command without the lease fds and release them when it exits.

    The child closes the lease descriptors before exec, and they are also
    close-on-exec, so a shell that backgrounds work cannot keep the flock.
    This waits only for that direct child. SIGINT stays with the child so
    this process keeps the lease until the child exits. It does not signal
    the child or any process the child started.
    """
    gl = _gl()
    gpu_ids = [gpu_id for gpu_id, _ in chosen]
    device_nodes = [gl.gpu_device_path(vendor, gpu_id) for gpu_id in gpu_ids]
    device_node = device_nodes[0]
    env = child_env(vendor, gpu_ids, device_node)
    requires_gpu = gl.nextpnr_requires_gpu(command)
    output_pipes = None
    if requires_gpu:
        stdout_read, stdout_write = os.pipe()
        stderr_read, stderr_write = os.pipe()
        os.set_blocking(stdout_read, False)
        os.set_blocking(stderr_read, False)
        output_pipes = (stdout_read, stdout_write, stderr_read, stderr_write)
    previous_interrupt = signal.signal(signal.SIGINT, signal.SIG_IGN)
    try:
        pid = os.fork()
    except OSError:
        signal.signal(signal.SIGINT, previous_interrupt)
        if output_pipes is not None:
            for fd in output_pipes:
                os.close(fd)
        gl.release(chosen)
        raise
    if pid == 0:
        if output_pipes is not None:
            stdout_read, stdout_write, stderr_read, stderr_write = output_pipes
            os.close(stdout_read)
            os.close(stderr_read)
            os.dup2(stdout_write, 1)
            os.dup2(stderr_write, 2)
            os.close(stdout_write)
            os.close(stderr_write)
        exec_command(chosen, command, env)
    apple_discovery_deadline = time.monotonic() + gl.APPLE_CLIENT_DISCOVERY_WINDOW
    selector = selectors.DefaultSelector()
    evidence = GpuRouteOutput(vendor)
    if output_pipes is not None:
        stdout_read, stdout_write, stderr_read, stderr_write = output_pipes
        os.close(stdout_write)
        os.close(stderr_write)
        selector.register(stdout_read, selectors.EVENT_READ, 1)
        selector.register(stderr_read, selectors.EVENT_READ, 2)
    opened_gpu = False
    try:
        while True:
            if not requires_gpu:
                requires_gpu = gl.process_tree_requires_gpu(pid)
            if requires_gpu and not opened_gpu:
                opened_gpu = gl.process_tree_uses_gpu(
                    pid, vendor, device_nodes,
                    refresh_apple_clients=(vendor == 'apple' and evidence.backend is None
                                           and not evidence.cpu_fallback
                                           and time.monotonic() < apple_discovery_deadline))
            if output_pipes is not None:
                selector.select(gl.GPU_MONITOR_INTERVAL)
                drain_route_output(selector, evidence)
            try:
                waited, status = os.waitpid(pid, os.WNOHANG)
            except InterruptedError:
                continue
            if waited == pid:
                break
            if output_pipes is None:
                time.sleep(gl.GPU_MONITOR_INTERVAL)
        if output_pipes is not None:
            while selector.get_map():
                if not selector.select(0):
                    break
                drain_route_output(selector, evidence)
    finally:
        for key in list(selector.get_map().values()):
            try:
                selector.unregister(key.fd)
            except (KeyError, ValueError):
                pass
            try:
                os.close(key.fd)
            except OSError:
                pass
        selector.close()
        signal.signal(signal.SIGINT, previous_interrupt)
        gl.release(chosen)
    return route_status(vendor, gpu_ids, device_nodes, requires_gpu, opened_gpu, evidence,
                        output_pipes is not None, status)


def route_status(vendor, gpu_ids, device_nodes, requires_gpu, opened_gpu, evidence, captured,
                 status):
    """Exit status for CMD, failing a GPU route that did not prove GPU use."""
    # FES-pinned DeanoC/nextpnr 9128800f passes cfg.device to
    # create_device_backend() and logs "backend ... ready" only after
    # backend->init() succeeds (common/route/gpurouter.cc:2709-2759). HIP and
    # CUDA share DeviceBackend::init (common/route/gpu/gpuroute_kernel.cuh:
    # 725-769); it selects device_ before querying/allocating state and
    # synchronizes before success. CUDA's runtime aliases are in
    # common/route/gpu/gpuroute_compat.h:26-54.
    backend_evidence = (
        captured
        and evidence.backend == evidence.expected_backend
        and not evidence.cpu_fallback
    )
    mapped_nodes = [node for node in device_nodes if node]
    if vendor == 'apple' and backend_evidence and mapped_nodes:
        # nextpnr's Metal backend logs "backend metal:<registry id>:<name>
        # ready" only after it initialised that MTLDevice. It must be the
        # leased one.
        backend_evidence = 'metal:' + (evidence.device or '') in mapped_nodes
    if requires_gpu and (evidence.cpu_fallback or not (opened_gpu or backend_evidence)):
        if evidence.cpu_fallback:
            print('gpu-run: nextpnr reported the CPU reference backend; refusing silent CPU fallback',
                  file=sys.stderr)
        else:
            if mapped_nodes:
                expected = (mapped_nodes[0] if len(mapped_nodes) == 1 else
                            'one of %s' % ', '.join(mapped_nodes))
            else:
                expected = 'a device node for %s GPU %s (mapping unavailable)' % (vendor, gpu_ids[0])
            if vendor == 'amd':
                opened = '/dev/kfd and %s' % expected
            elif vendor == 'apple':
                opened = 'Metal GPU %s' % expected
            else:
                opened = expected
            print('gpu-run: nextpnr never opened leased GPU device %s and did not prove a live backend; refusing silent CPU fallback' % opened,
                  file=sys.stderr)
        if os.WIFEXITED(status) and os.WEXITSTATUS(status) == 0:
            return 70
    if os.WIFEXITED(status):
        return os.WEXITSTATUS(status)
    if os.WIFSIGNALED(status):
        return 128 + os.WTERMSIG(status)
    return 1


def job_slot_directory(directory, owner):
    """Per-owner job-slot lease directory inside the GPU lease directory."""
    gl = _gl()
    if gl.ID_RE.fullmatch(owner) and owner not in ('.', '..'):
        name = owner
    else:
        name = 'sha256-' + hashlib.sha256(owner.encode('utf-8', 'surrogateescape')).hexdigest()
    return Path(directory) / 'jobs' / name


def acquire_job_slot(directory, vendor, owner, label, command, slots):
    """Wait first come, first served for one of the owner's phase-lease job slots.

    A slot directory has the GPU lease layout with one lock file per slot, so
    acquire() provides the flock, FIFO and crash behaviour. Passing the slot
    count as the owner cap counts every held slot, so jobs started with
    different caps still respect their own. The job holds no GPU while it
    waits here.
    """
    gl = _gl()
    gl.ensure_private_subdir(Path(directory) / 'jobs')
    slot_directory = gl.ensure_lease_dir(job_slot_directory(directory, owner))
    slot_ids = [str(index) for index in range(slots)]
    return gl.acquire(slot_directory, slot_ids, 1, vendor, owner, label, command, slots, True, None)


def phase_child_env(vendor, lease_fd):
    """Environment for a --phase-lease command, which starts without a grant."""
    env = os.environ.copy()
    for key in ('HIP_VISIBLE_DEVICES', 'ROCR_VISIBLE_DEVICES', 'CUDA_VISIBLE_DEVICES',
                'CUDA_DEVICE_ORDER', 'FES_GPU_IDS', 'GPU_RUN_DEVICE', 'GPU_RUN_EXPECTED_DEVICE'):
        env.pop(key, None)
    env['GPU_LEASE_FD'] = str(lease_fd)
    env['NEXTPNR_REQUIRE_GPU'] = '1'
    if vendor == 'nvidia':
        # Granted ids are nvidia-smi indices, which follow PCI bus order.
        env['CUDA_DEVICE_ORDER'] = 'PCI_BUS_ID'
    return env


class PhaseConnection:
    """gpu-run's end of the GPU_LEASE_FD socketpair."""

    def __init__(self, sock):
        sock.setblocking(False)
        self.sock = sock
        self.buffer = b''
        self.discarding = False

    @property
    def open(self):
        return self.sock is not None

    def fileno(self):
        return self.sock.fileno()

    def close(self):
        if self.sock is not None:
            self.sock.close()
            self.sock = None
        self.buffer = b''

    def receive(self):
        """Buffer what has arrived. EOF or a socket error closes the connection."""
        gl = _gl()
        while self.sock is not None and len(self.buffer) <= 4 * gl.PHASE_REQUEST_LIMIT:
            try:
                chunk = self.sock.recv(4096)
            except (BlockingIOError, InterruptedError):
                return
            except OSError:
                chunk = b''
            if not chunk:
                self.close()
                return
            self.buffer += chunk

    def requests(self):
        """Yield complete request lines; an overlong line yields one '' instead."""
        gl = _gl()
        while self.sock is not None:
            newline = self.buffer.find(b'\n')
            if newline < 0:
                if len(self.buffer) > gl.PHASE_REQUEST_LIMIT:
                    self.buffer = b''
                    if not self.discarding:
                        self.discarding = True
                        yield ''
                return
            raw = self.buffer[:newline]
            self.buffer = self.buffer[newline + 1:]
            if self.discarding:
                self.discarding = False
                continue
            if len(raw) > gl.PHASE_REQUEST_LIMIT:
                yield ''
                continue
            try:
                yield raw.decode('ascii')
            except UnicodeDecodeError:
                yield ''

    def reply(self, text):
        """Send one reply line. A peer that cannot take it is treated as closed."""
        gl = _gl()
        data = (text + '\n').encode('ascii')
        deadline = time.monotonic() + gl.PHASE_REPLY_TIMEOUT
        while data and self.sock is not None:
            try:
                data = data[self.sock.send(data):]
            except (BlockingIOError, InterruptedError):
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    self.close()
                    return
                select.select([], [self.sock], [], remaining)
            except OSError:
                self.close()


def execute_phase_lease(directory, ids, vendor, owner, label, command, cap, slot):
    """Run command with GPU_LEASE_FD, holding a GPU only while it asks for one.

    gpu-run keeps the job slot until the command exits and serves one request
    at a time. ACQUIRE waits through acquire() and RELEASE calls release(), so
    the flock, FIFO, backfill and owner cap rules are those of whole-command
    leases. The command never inherits the slot or a grant: a grant ends at
    RELEASE, when the socket closes, or when the command exits. Like execute(),
    this waits only for the direct child and never signals any process.
    """
    gl = _gl()
    queue_name = gl.YIELD_QUEUE if owner in gl.YIELDING_OWNERS else gl.QUEUE
    try:
        if queue_name == gl.YIELD_QUEUE:
            gl.ensure_private_subdir(Path(directory) / gl.YIELD_QUEUE)
        broker, client = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
    except BaseException:
        gl.release(slot)
        raise
    requires_gpu = gl.nextpnr_requires_gpu(command)
    output_pipes = None
    if requires_gpu:
        stdout_read, stdout_write = os.pipe()
        stderr_read, stderr_write = os.pipe()
        os.set_blocking(stdout_read, False)
        os.set_blocking(stderr_read, False)
        output_pipes = (stdout_read, stdout_write, stderr_read, stderr_write)
    previous_interrupt = signal.signal(signal.SIGINT, signal.SIG_IGN)
    try:
        pid = os.fork()
    except OSError:
        signal.signal(signal.SIGINT, previous_interrupt)
        if output_pipes is not None:
            for fd in output_pipes:
                os.close(fd)
        broker.close()
        client.close()
        gl.release(slot)
        raise
    if pid == 0:
        try:
            # The command gets a copy above stdio that survives exec; every
            # other descriptor gpu-run opened is close-on-exec.
            lease_fd = fcntl.fcntl(client.fileno(), fcntl.F_DUPFD, 3)
            broker.close()
            client.close()
            if output_pipes is not None:
                stdout_read, stdout_write, stderr_read, stderr_write = output_pipes
                os.close(stdout_read)
                os.close(stderr_read)
                os.dup2(stdout_write, 1)
                os.dup2(stderr_write, 2)
                os.close(stdout_write)
                os.close(stderr_write)
            env = phase_child_env(vendor, lease_fd)
        except BaseException:
            os._exit(127)
        exec_command(slot, command, env)
    client.close()
    connection = PhaseConnection(broker)
    selector = selectors.DefaultSelector()
    evidence = GpuRouteOutput(vendor)
    if output_pipes is not None:
        stdout_read, stdout_write, stderr_read, stderr_write = output_pipes
        os.close(stdout_write)
        os.close(stderr_write)
        selector.register(stdout_read, selectors.EVENT_READ, 1)
        selector.register(stderr_read, selectors.EVENT_READ, 2)
    chosen = None
    granted_ids = []
    opened_gpu = False
    apple_discovery_deadline = None
    status = None

    def reap():
        nonlocal status
        if status is None:
            try:
                waited, raw_status = os.waitpid(pid, os.WNOHANG)
            except InterruptedError:
                return False
            if waited == pid:
                status = raw_status
        return status is not None

    def wait_for_input(timeout):
        fds = list(selector.get_map())
        if connection.open:
            fds.append(connection.fileno())
        try:
            select.select(fds, [], [], timeout)
        except InterruptedError:
            pass
        if output_pipes is not None:
            drain_route_output(selector, evidence)
        connection.receive()

    def pause(delay):
        # acquire() waits here. Keep forwarding output, and stop waiting once
        # the command has exited or closed its end of the socket.
        end = time.monotonic() + delay
        while True:
            wait_for_input(max(0.0, min(gl.GPU_MONITOR_INTERVAL, end - time.monotonic())))
            if not connection.open or reap():
                return True
            if time.monotonic() >= end:
                return False

    def answer(request):
        nonlocal chosen, apple_discovery_deadline
        if request == 'RELEASE':
            if chosen is None:
                return 'ERR not-held'
            gl.release(chosen)
            chosen = None
            apple_discovery_deadline = None
            return 'OK'
        match = ACQUIRE_RE.fullmatch(request)
        if match is None:
            return 'ERR unknown-command'
        if chosen is not None:
            return 'ERR already-held'
        if int(match.group(1)) != 1:
            return 'ERR unsupported-count'
        try:
            got = gl.acquire(directory, ids, 1, vendor, owner, label, command, cap, True, None,
                             queue_name, pause)
        except (gl.LeaseError, OSError) as error:
            print('gpu-run: phase lease failed: %s' % error, file=sys.stderr)
            return 'ERR lease-failed'
        if got is None:
            return None
        chosen = got
        apple_discovery_deadline = time.monotonic() + gl.APPLE_CLIENT_DISCOVERY_WINDOW
        granted_ids.extend(gpu_id for gpu_id, _ in got if gpu_id not in granted_ids)
        return 'GRANT ' + got[0][0]

    try:
        while True:
            if not requires_gpu:
                requires_gpu = gl.process_tree_requires_gpu(pid)
            if requires_gpu and chosen is not None and granted_ids and not opened_gpu:
                opened_gpu = gl.process_tree_uses_gpu(
                    pid, vendor, [gl.gpu_device_path(vendor, gpu_id) for gpu_id in granted_ids],
                    refresh_apple_clients=(vendor == 'apple' and evidence.backend is None
                                           and not evidence.cpu_fallback
                                           and apple_discovery_deadline is not None
                                           and time.monotonic() < apple_discovery_deadline))
            wait_for_input(gl.GPU_MONITOR_INTERVAL)
            for request in connection.requests():
                reply = answer(request)
                if reply is not None:
                    connection.reply(reply)
                if not connection.open:
                    break
            if not connection.open and chosen is not None:
                gl.release(chosen)
                chosen = None
            if reap():
                break
        if output_pipes is not None:
            while selector.get_map():
                if not selector.select(0):
                    break
                drain_route_output(selector, evidence)
    finally:
        for key in list(selector.get_map().values()):
            try:
                selector.unregister(key.fd)
            except (KeyError, ValueError):
                pass
            try:
                os.close(key.fd)
            except OSError:
                pass
        selector.close()
        connection.close()
        signal.signal(signal.SIGINT, previous_interrupt)
        if chosen is not None:
            gl.release(chosen)
        gl.release(slot)
    if requires_gpu and not granted_ids:
        print('gpu-run: nextpnr never requested a GPU phase on GPU_LEASE_FD; refusing GPU use without a lease',
              file=sys.stderr)
        if os.WIFEXITED(status) and os.WEXITSTATUS(status) == 0:
            return 70
        requires_gpu = False
    device_nodes = [gl.gpu_device_path(vendor, gpu_id) for gpu_id in granted_ids]
    return route_status(vendor, granted_ids, device_nodes, requires_gpu, opened_gpu, evidence,
                        output_pipes is not None, status)
