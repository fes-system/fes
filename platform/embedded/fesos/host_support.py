"""Host-only QEMU transport and screenshot helpers for the native experiment."""
import contextlib
import hashlib
import json
import os
from pathlib import Path
import re
import selectors
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import zlib


FRAME = re.compile(r'FES_FRAME seq=(\d+) room=(\S+) kind=(\S+) game=(\S+) safe=(\d+) label="((?:[^"\\\r\n]|\\.)*)"\r?\n')


def frames(text):
    """Tenfoot's frame lines: the open room, its published destination and
    the safe area in thousandths. "-" marks an empty field."""
    return [dict(zip(("seq", "room", "kind", "game", "safe", "label"),
                     (int(m[0]), m[1], m[2], m[3], int(m[4]), json.loads('"' + m[5] + '"'))))
            for m in FRAME.findall(text)]


def network_catalog(text):
    """Admit only a complete probe line; UART reads may split any byte."""
    lines = re.findall(r"^FES_NETWORK_PROBE PASS ids=(\[[^\r\n]*\]) stats=[^\r\n]*\r?\n", text, re.MULTILINE)
    if not lines:
        return None
    if len(lines) != 1:
        raise ValueError("multiple network probe completions")
    ids = json.loads(lines[0])
    if not isinstance(ids, list) or any(not isinstance(value, str) for value in ids):
        raise ValueError("invalid network catalog identities")
    return ids


def png_from_ppm(source, target):
    """Convert QMP's binary PPM to PNG without an optional imaging dependency."""
    data = source.read_bytes()
    position = 0
    tokens = []
    while len(tokens) < 4:
        while position < len(data) and data[position] in b" \t\r\n":
            position += 1
        if position < len(data) and data[position] == ord("#"):
            position = data.index(b"\n", position) + 1
            continue
        end = position
        while end < len(data) and data[end] not in b" \t\r\n":
            end += 1
        tokens.append(data[position:end])
        position = end
    if tokens[0] != b"P6" or tokens[3] != b"255":
        raise ValueError("QMP screenshot is not an 8-bit RGB PPM")
    width, height = int(tokens[1]), int(tokens[2])
    # The raster follows exactly one whitespace delimiter. Do not skip raster
    # bytes whose value happens to be whitespace.
    if data[position:position + 2] == b"\r\n":
        position += 2
    else:
        position += 1
    pixels = data[position:]
    if width <= 0 or height <= 0 or len(pixels) != width * height * 3:
        raise ValueError("invalid QMP screenshot dimensions/raster")
    def chunk(kind, payload):
        return (struct.pack(">I", len(payload)) + kind + payload +
                struct.pack(">I", zlib.crc32(kind + payload)))
    rows = b"".join(b"\0" + pixels[y * width * 3:(y + 1) * width * 3]
                    for y in range(height))
    target.write_bytes(b"\x89PNG\r\n\x1a\n" +
                       chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)) +
                       chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))
    return {"width": width, "height": height,
            "sha256": hashlib.sha256(target.read_bytes()).hexdigest(),
            "path": target.name, "ppm_path": source.name}


class Guest:
    """Own one QEMU process, its Unix serial socket and its QMP connection."""
    def __init__(self, qemu, elf, directory, record_command, *, disk=None, display="none", usb=False, ui=True, video=False,
                 boot_firmware=None, image_address=None, hostfwd=None, smp=1):
        if (boot_firmware is None) != (image_address is None):
            raise ValueError("boot firmware and image address must be supplied together")
        self.directory = Path(directory)
        self.directory.mkdir()
        self.temporary = tempfile.TemporaryDirectory(prefix="fes-native-")
        base = Path(self.temporary.name)
        self.serial_path, self.qmp_path = base / "serial", base / "qmp"
        self.log = bytearray()
        self.console = (self.directory / "console.log").open("wb")
        self.process = self.serial = self.qmp = None
        self._serial_lock = threading.Lock()
        self._serial_cond = threading.Condition(self._serial_lock)
        self._serial_stop = threading.Event()
        self._serial_echo = False
        self._serial_thread = None
        self.qmp_ready = False
        self.qmp_buffer = bytearray()
        self.stderr = (self.directory / "qemu.log").open("wb")
        self.started = time.monotonic()
        self.usb = usb
        machine = "virt,gic-version=3,highmem=off" if usb else "virt,gic-version=3"
        if boot_firmware is not None:
            machine += ",virtualization=on"
        self.command = [str(qemu), "-machine", machine, "-cpu", "cortex-a53",
                        "-m", "512M", "-smp", str(smp), "-display", display,
                        "-monitor", "none", "-chardev",
                        f"socket,id=console,path={self.serial_path},server=on,wait=on",
                        "-serial", "chardev:console", "-qmp",
                        f"unix:{self.qmp_path},server=on,wait=off"]
        if boot_firmware is None:
            self.command += ["-kernel", str(elf)]
        else:
            self.command += ["-bios", str(boot_firmware), "-device",
                             f"loader,file={elf},addr={image_address:#x},force-raw=on"]
        if disk:
            self.command += ["-global", "virtio-mmio.force-legacy=false", "-drive",
                             f"file={disk},if=none,id=bootdisk,format=raw,cache=writeback",
                             "-device", "virtio-blk-device,drive=bootdisk"]
        if (disk and ui) or video:
            self.command += ["-device", "ramfb"]
        if disk and ui:
            netdev = "user,id=hostnet"
            if hostfwd:
                if isinstance(hostfwd, str):
                    netdev += f",hostfwd={hostfwd}"
                else:
                    for rule in hostfwd:
                        netdev += f",hostfwd={rule}"
            self.command += ["-netdev", netdev, "-device",
                             "virtio-net-device,netdev=hostnet,mac=52:54:00:12:34:56",
                             "-object", f"filter-dump,id=packets,netdev=hostnet,file={self.directory / 'network.pcap'}"]
        else:
            self.command += ["-net", "none"]
        if usb:
            self.command += ["-device", "qemu-xhci,id=xhci,addr=1", "-device",
                             f"usb-kbd,bus=xhci.0,pcap={self.directory / 'usb.pcap'}"]
        record_command(self.command)
        try:
            self.process = subprocess.Popen(self.command, stdout=self.stderr, stderr=self.stderr)
            # wait=on holds CPU startup until this socket is attached, retaining
            # the first guest log byte without a competing serial reader.
            self.serial = self.connect(self.serial_path)
            self.serial.setblocking(False)
            self.start_serial_drain()
            self.qmp = self.connect(self.qmp_path)
            self.negotiate_qmp()
            self.qmp_ready = True
        except BaseException:
            self.close()
            raise

    def connect(self, path):
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            connection = socket.socket(socket.AF_UNIX)
            try:
                connection.connect(str(path))
                return connection
            except (FileNotFoundError, ConnectionRefusedError):
                connection.close()
                if self.process.poll() is not None:
                    raise RuntimeError(f"QEMU exited during startup; inspect {self.directory / 'qemu.log'}")
                time.sleep(0.02)
        raise RuntimeError(f"QEMU socket startup timed out: {path}")

    def _ensure_serial_sync(self):
        if getattr(self, "_serial_lock", None) is None:
            self._serial_lock = threading.Lock()
            self._serial_cond = threading.Condition(self._serial_lock)
            self._serial_stop = threading.Event()
            self._serial_echo = False
            self._serial_thread = None

    def start_serial_drain(self):
        self._ensure_serial_sync()
        if self._serial_thread is not None and self._serial_thread.is_alive():
            return
        self._serial_stop.clear()
        self._serial_thread = threading.Thread(
            target=self._drain_serial_loop, name="qemu-serial-drain", daemon=True)
        self._serial_thread.start()

    def _stop_serial_drain(self):
        thread = getattr(self, "_serial_thread", None)
        if thread is None:
            return
        self._serial_stop.set()
        thread.join(timeout=2)
        self._serial_thread = None

    def _drain_serial_loop(self):
        try:
            with selectors.DefaultSelector() as selector:
                selector.register(self.serial, selectors.EVENT_READ)
                while not self._serial_stop.is_set():
                    if not selector.select(0.05):
                        continue
                    chunks = []
                    eof = False
                    while True:
                        try:
                            data = self.serial.recv(65536)
                        except BlockingIOError:
                            break
                        except OSError:
                            eof = True
                            break
                        if not data:
                            eof = True
                            break
                        chunks.append(data)
                    if chunks:
                        joined = b"".join(chunks)
                        with self._serial_lock:
                            self.log.extend(joined)
                            self.console.write(joined)
                            self.console.flush()
                            echo = self._serial_echo
                            self._serial_cond.notify_all()
                        if echo:
                            sys.stdout.buffer.write(joined)
                            sys.stdout.buffer.flush()
                    if eof:
                        break
        finally:
            with self._serial_lock:
                self._serial_cond.notify_all()

    @property
    def text(self):
        lock = getattr(self, "_serial_lock", None)
        if lock is not None:
            with lock:
                return bytes(self.log).decode(errors="replace")
        return self.log.decode(errors="replace")

    def negotiate_qmp(self, timeout=5):
        deadline = time.monotonic() + timeout
        while True:
            message = self.read_qmp(deadline, "greeting", limit=65536)
            greeting = message.get("QMP")
            if (isinstance(greeting, dict) and isinstance(greeting.get("version"), dict)
                    and isinstance(greeting.get("capabilities"), list)
                    and message.keys().isdisjoint(("event", "return", "error"))):
                break
            # QEMU can enqueue an event as its monitor socket is opening.
            # Never treat a command response or an error as the greeting.
            if (isinstance(message.get("event"), str) and message["event"]
                    and message.keys().isdisjoint(("QMP", "return", "error"))):
                continue
            raise RuntimeError(f"unexpected QMP greeting: {str(message)[:256]}")
        self.execute("qmp_capabilities", deadline=deadline)

    def read_qmp(self, deadline, phase, *, limit=None):
        # Commands and the greeting share one buffer. A recv can contain a
        # partial line or several complete records. Drain UART concurrently so
        # a chatty guest can make progress while the monitor is starting.
        drain_active = getattr(self, "_serial_thread", None) is not None
        with selectors.DefaultSelector() as selector:
            selector.register(self.qmp, selectors.EVENT_READ, "qmp")
            if not drain_active:
                selector.register(self.serial, selectors.EVENT_READ, "serial")
            while True:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise RuntimeError(f"QMP {phase} timed out")
                end = self.qmp_buffer.find(b"\n")
                if limit is not None and (end if end >= 0 else len(self.qmp_buffer)) > limit:
                    raise RuntimeError(f"QMP {phase} record exceeds {limit} bytes")
                if end >= 0:
                    line = self.qmp_buffer[:end]
                    del self.qmp_buffer[:end + 1]
                    response = json.loads(line)
                    if not isinstance(response, dict):
                        raise RuntimeError(f"unexpected QMP {phase}: {line[:256]!r}")
                    return response
                for key, _ in selector.select(remaining):
                    if key.data == "serial":
                        self.pump(0)
                    else:
                        data = self.qmp.recv(65536)
                        if not data:
                            raise RuntimeError(f"QMP disconnected during {phase}")
                        self.qmp_buffer.extend(data)

    def execute(self, command, arguments=None, *, deadline=None):
        if deadline is None:
            deadline = time.monotonic() + 5
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise RuntimeError(f"QMP {command} timed out")
        self.qmp.settimeout(remaining)
        request = {"execute": command}
        if arguments is not None:
            request["arguments"] = arguments
        self.qmp.sendall(json.dumps(request).encode() + b"\n")
        while True:
            response = self.read_qmp(deadline, command, limit=65536 if command == "qmp_capabilities" else None)
            if "error" in response:
                raise RuntimeError(f"QMP {command}: {response['error']}")
            if "return" in response:
                return response["return"]

    def pump(self, timeout=0.1, echo=False):
        if getattr(self, "_serial_thread", None) is not None:
            if timeout > 0:
                with self._serial_lock:
                    seen = len(self.log)
                    self._serial_cond.wait_for(lambda: len(self.log) != seen, timeout=timeout)
            if re.search(r"panic:|\bFAIL\b|fatal error:", self.text):
                raise RuntimeError(f"guest failure; inspect {self.directory / 'console.log'}")
            return
        with selectors.DefaultSelector() as selector:
            selector.register(self.serial, selectors.EVENT_READ)
            if not selector.select(timeout):
                return
        try:
            data = self.serial.recv(65536)
        except BlockingIOError:
            return
        if data:
            self.log.extend(data)
            self.console.write(data)
            self.console.flush()
            if echo:
                sys.stdout.buffer.write(data)
                sys.stdout.buffer.flush()
        if re.search(r"panic:|\bFAIL\b|fatal error:", self.text):
            raise RuntimeError(f"guest failure; inspect {self.directory / 'console.log'}")

    def wait(self, predicate, timeout, description):
        deadline = time.monotonic() + timeout
        while True:
            if predicate(self.text):
                return self.text
            if self.process.poll() is not None:
                raise RuntimeError(f"QEMU exited before {description}")
            if time.monotonic() >= deadline:
                raise RuntimeError(f"timed out waiting for {description}")
            self.pump(min(0.1, deadline - time.monotonic()))

    def send(self, data):
        # These short test/terminal writes fit the Unix socket send buffer.
        self.serial.sendall(data)

    def press(self, key):
        if self.usb:
            self.execute("send-key", {"keys": [{"type": "qcode", "data": key}], "hold-time": 50})
        else:
            self.send({"right": b"\x1b[C", "equal": b"=", "minus": b"-"}[key])

    def screenshot(self, name):
        ppm = self.directory / (name + ".ppm")
        self.execute("screendump", {"filename": str(ppm)})
        result = png_from_ppm(ppm, ppm.with_suffix(".png"))
        result["path"] = str(Path(self.directory.name) / result["path"])
        result["ppm_path"] = str(Path(self.directory.name) / result["ppm_path"])
        return result

    def interactive(self):
        # QEMU's SDL window shows ramfb; key bytes are deliberately collected
        # from this terminal, not claimed as a USB keyboard controller.
        import termios
        import tty
        print("Interactive: USB keys use the QEMU window; UART keys use this terminal. "
              "Ctrl-] in this terminal exits.", flush=True)
        descriptor = sys.stdin.fileno()
        saved = termios.tcgetattr(descriptor) if os.isatty(descriptor) else None
        drain_active = getattr(self, "_serial_thread", None) is not None
        try:
            if saved is not None:
                tty.setraw(descriptor)
            if drain_active:
                with self._serial_lock:
                    self._serial_echo = True
            with selectors.DefaultSelector() as selector:
                selector.register(descriptor, selectors.EVENT_READ, "stdin")
                if not drain_active:
                    selector.register(self.serial, selectors.EVENT_READ, "serial")
                while self.process.poll() is None:
                    for key, _ in selector.select(0.1):
                        if key.data == "serial":
                            self.pump(0, echo=True)
                        else:
                            data = os.read(descriptor, 64)
                            if not data or b"\x1d" in data:
                                return
                            if not self.usb:
                                self.send(data)
        finally:
            if drain_active:
                with self._serial_lock:
                    self._serial_echo = False
            if saved is not None:
                termios.tcsetattr(descriptor, termios.TCSADRAIN, saved)

    def close(self):
        if self.process is not None and self.process.poll() is None:
            try:
                if self.qmp_ready:
                    self.execute("quit")
            except (OSError, RuntimeError):
                pass
            try:
                self.process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                self.process.terminate()
                try:
                    self.process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    self.process.kill()
                    self.process.wait()
        self._stop_serial_drain()
        if self.serial is not None:
            self.serial.setblocking(False)
            lock = getattr(self, "_serial_lock", None)
            with contextlib.suppress(OSError):
                while True:
                    data = self.serial.recv(65536)
                    if not data:
                        break
                    if lock is not None:
                        with lock:
                            self.log.extend(data)
                    else:
                        self.log.extend(data)
            self.serial.close()
        if self.qmp is not None:
            self.qmp.close()
        self.stderr.close()
        self.console.close()
        lock = getattr(self, "_serial_lock", None)
        if lock is not None:
            with lock:
                final_bytes = bytes(self.log)
        else:
            final_bytes = bytes(self.log)
        (self.directory / "console.log").write_bytes(final_bytes)
        self.temporary.cleanup()

    def __enter__(self):
        return self

    def __exit__(self, exception_type, *_):
        if exception_type is not None and self.qmp_ready:
            with contextlib.suppress(OSError, RuntimeError, ValueError):
                self.screenshot("failure")
        self.close()


_SNTP_EPOCH_DELTA = 2208988800


def _encode_ntp_timestamp(unix_time):
    whole = int(unix_time)
    frac = int((unix_time - whole) * (1 << 32)) & 0xFFFFFFFF
    secs = (whole + _SNTP_EPOCH_DELTA) & 0xFFFFFFFF
    return struct.pack(">II", secs, frac)


def _decode_dns_qname(packet, offset):
    labels = []
    pos = offset
    while pos < len(packet):
        length = packet[pos]
        pos += 1
        if length == 0:
            return ".".join(labels), pos
        if length & 0xC0 or pos + length > len(packet):
            return None, pos
        labels.append(packet[pos:pos + length].decode("ascii", errors="replace"))
        pos += length
    return None, pos


class LocalDNSServer:
    """Minimal loopback RFC 1035 IPv4 A-record responder for offline QEMU tests."""

    def __init__(self, records):
        self._records = {k.lower().rstrip("."): socket.inet_aton(v) for k, v in records.items()}
        self._lock = threading.Lock()
        self._queries = []
        self._stop = threading.Event()
        self._sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._sock.bind(("127.0.0.1", 0))
        self._sock.settimeout(0.1)
        self.port = self._sock.getsockname()[1]
        self._thread = threading.Thread(target=self._serve, daemon=True)
        self._thread.start()

    @property
    def queries(self):
        with self._lock:
            return list(self._queries)

    def _serve(self):
        while not self._stop.is_set():
            try:
                data, addr = self._sock.recvfrom(512)
            except socket.timeout:
                continue
            except OSError:
                break
            reply = self._handle(data)
            if reply is not None:
                with contextlib.suppress(OSError):
                    self._sock.sendto(reply, addr)

    def _handle(self, data):
        if len(data) < 12:
            return None
        qid, flags, qdcount, _, _, _ = struct.unpack(">HHHHHH", data[:12])
        if (flags & 0x8000) != 0 or qdcount < 1:
            return None
        qname, next_off = _decode_dns_qname(data, 12)
        if qname is None or next_off + 4 > len(data):
            return None
        qtype, qclass = struct.unpack(">HH", data[next_off:next_off + 4])
        question = data[12:next_off + 4]
        canonical = qname.lower().rstrip(".")
        with self._lock:
            self._queries.append(canonical)
        rd = flags & 0x0100
        ip_bytes = self._records.get(canonical)
        if ip_bytes is not None and qtype == 1 and qclass == 1:
            hdr = struct.pack(">HHHHHH", qid, 0x8480 | rd, 1, 1, 0, 0)
            ans = struct.pack(">HHHIH", 0xC00C, 1, 1, 60, 4) + ip_bytes
            return hdr + question + ans
        rcode = 3 if ip_bytes is None else 0
        hdr = struct.pack(">HHHHHH", qid, 0x8480 | rd | rcode, 1, 0, 0, 0)
        return hdr + question

    def close(self):
        self._stop.set()
        with contextlib.suppress(OSError):
            self._sock.close()
        self._thread.join(timeout=2)

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.close()


class LocalSNTPServer:
    """Minimal loopback RFC 4330 SNTPv4 stratum-1 responder for offline QEMU tests."""

    def __init__(self):
        self._lock = threading.Lock()
        self._requests = 0
        self._stop = threading.Event()
        self._sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._sock.bind(("127.0.0.1", 0))
        self._sock.settimeout(0.1)
        self.port = self._sock.getsockname()[1]
        self._thread = threading.Thread(target=self._serve, daemon=True)
        self._thread.start()

    @property
    def requests(self):
        with self._lock:
            return self._requests

    def _serve(self):
        while not self._stop.is_set():
            try:
                data, addr = self._sock.recvfrom(512)
            except socket.timeout:
                continue
            except OSError:
                break
            reply = self._handle(data)
            if reply is not None:
                with contextlib.suppress(OSError):
                    self._sock.sendto(reply, addr)

    def _handle(self, data):
        if len(data) < 48 or (data[0] & 0x07) != 3:
            return None
        rx = time.time()
        with self._lock:
            self._requests += 1
        originate = data[40:48]
        tx = time.time()
        return (
            bytes([(4 << 3) | 4, 1, data[2], 0xEC])
            + b"\x00" * 8
            + b"LOCL"
            + _encode_ntp_timestamp(rx)
            + originate
            + _encode_ntp_timestamp(rx)
            + _encode_ntp_timestamp(tx)
        )

    def close(self):
        self._stop.set()
        with contextlib.suppress(OSError):
            self._sock.close()
        self._thread.join(timeout=2)

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.close()
