#!/usr/bin/env python3
"""Build native Go and verify QEMU boot, real catalog, input and FAT32 persistence.

No dependencies are downloaded. Tenfoot uses a private local FogCast host and
synthetic .sfc catalog files, a regular-file FAT32 disk, virtio networking,
ramfb display and an xHCI USB keyboard (or explicit UART diagnostic input). No physical device is opened.
"""
from datetime import datetime, timezone
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import socket
import struct
import subprocess
import sys
import time
from urllib.parse import urlparse
from urllib.request import urlopen

from host_support import frames
from run_args import parse_and_validate_args

APP = Path(__file__).resolve().parent
ROOT = APP.parents[2]
sys.path.insert(0, str(APP.parent))
from experiment import require_experiment
LAYOUT_NEXT = {"grid": "shelf", "shelf": "list", "list": "grid"}


def sha(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def _free_tcp_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def _prepare_tenfoot_packages(root):
    producer = root / "sources/misteross/scripts/core_package.py"
    spec = importlib.util.spec_from_file_location("fes_tenfoot_package_headers", producer)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    base = root / "sources/FogCast/corepackage/testdata/core-bundle-v2"
    index = base / "cases.json"
    cases = {case["name"]: case for case in json.loads(index.read_text())}
    sources = {producer, root / "sources/misteross/scripts/rfc3986_validator.py", index}
    archives = []
    for case_name in ("valid-basic", "valid-semver-prerelease-build"):
        case = cases[case_name]
        manifest_path = base / case["manifest"]
        payload_path = base / case["payload"]
        sources.update((manifest_path, payload_path))
        manifest = manifest_path.read_bytes()
        payload = payload_path.read_bytes()
        archive = bytearray()
        for member_name, body in (("manifest.toml", manifest), ("core.rbf", payload)):
            archive.extend(module._ustar_header(member_name, len(body)))
            archive.extend(body)
            archive.extend(b"\0" * (-len(body) % 512))
        archive.extend(b"\0" * 1024)
        archives.append((case_name, case["package_id"], bytes(archive)))
    return archives, sources


def objects(stream):
    decoder = json.JSONDecoder()
    position = 0
    while position < len(stream):
        while position < len(stream) and stream[position].isspace():
            position += 1
        if position == len(stream):
            break
        value, position = decoder.raw_decode(stream, position)
        yield value


def stop(process):
    if process is not None and process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=3)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


def main():
    args, output, disk = parse_and_validate_args(ROOT, require_experiment, __doc__)
    if args is None:
        return 0
    from run_suites import PROGRAM_RUNNERS, RunContext
    output.mkdir(parents=True, mode=0o700)
    compiler, qemu = args.compiler.resolve(), args.qemu.resolve()
    env = dict(os.environ, GOOS="tamago", GOARCH="arm64", CGO_ENABLED="0",
               GOOSPKG="github.com/usbarmory/tamago", GOTOOLCHAIN="local",
               GOENV="off", GOWORK="off", GOPROXY="off", GOSUMDB="off",
               GOMODCACHE=str(args.module_cache.resolve()),
               GOCACHE=str(ROOT / "out/embedded-base-tools/tamago/cache"))
    record = {"status": "incomplete", "program": args.program,
              "classification": "QEMU-only native Go bare metal; not DE25 hardware",
              "commands": [], "environment": {k: env[k] for k in (
                  "GOOS", "GOARCH", "CGO_ENABLED", "GOOSPKG", "GOTOOLCHAIN",
                  "GOENV", "GOWORK", "GOPROXY", "GOSUMDB", "GOMODCACHE", "GOCACHE")},
              "input": args.input if args.program in ("tenfoot", "play") else None,
              "limitations": ["QEMU USB is not a DE25 DWC2 controller",
                              "virtio block is not a physical SD controller",
                              "synthetic catalog files are not playable ROMs",
                              "clean-reboot persistence is not power-loss atomicity"]}
    host_process, host_log, disk_lock = None, None, None
    export_server, export_thread = None, None
    if args.program in ("packages", "admission", "play"):
        record["limitations"] = ["package inspection is not hardware admission",
                                 "synthetic shared corpus, not deployable RBFs",
                                 "no FPGA programming or ROM linking",
                                 "largest production-package latency is unqualified"]

    def save():
        (output / "result.json").write_text(json.dumps(record, indent=2) + "\n")

    def command_record(command):
        record["commands"].append([str(x) for x in command])
        save()

    def checked(name, command, *, native=False, utc=False, extra_env=None):
        command_record(command)
        run_env = env if native else os.environ
        if utc or extra_env:
            run_env = dict(run_env)
        if utc:
            run_env["TZ"] = "UTC"
        if extra_env:
            run_env.update(extra_env)
        result = subprocess.run([str(x) for x in command], cwd=APP,
                                env=run_env,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=180)
        (output / (name + ".log")).write_bytes(result.stdout)
        if result.returncode:
            raise RuntimeError(f"{name} exited {result.returncode}; inspect {output / (name + '.log')}")
        return result.stdout.decode(errors="replace")

    def preferences(name):
        path = output / (name + ".json")
        checked(name, ["mcopy", "-m", "-i", disk, "::FES/PREFS.JSON", path], utc=True)
        mtime = datetime.fromtimestamp(path.stat().st_mtime, tz=timezone.utc)
        return json.loads(path.read_bytes().rstrip(b" \r\n\t\0")), mtime

    def prepare_host():
        nonlocal host_process, host_log
        host = args.host.resolve()
        record["host_sha256"] = sha(host)
        directory = output / "host"
        library = directory / "library"
        library.mkdir(parents=True)
        # Real directory scanning and HTTP serving, with deliberately synthetic
        # files. Nothing attempts to execute or qualify these as game software.
        for number, name in enumerate(("Aster", "Borealis", "Comet"), 1):
            (library / (name + ".sfc")).write_bytes(
                (f"FES synthetic catalog sample {number}: {name}\n".encode() * 1024)[:32768])
        record["catalog_files_sha256"] = {p.name: sha(p) for p in sorted(library.iterdir())}
        config = directory / "config.toml"
        config.write_text('selected_target = "unavailable"\nrequest_timeout_seconds = 3\nupload_timeout_seconds = 5\n' +
                          f"state = {json.dumps(str(directory / 'state'))}\n" +
                          f"staging = {json.dumps(str(directory / 'staging'))}\n" +
                          '[[targets]]\nname = "unavailable"\nenabled = false\n' +
                          '[[libraries]]\nid = "native-snes"\nsystem = "snes"\n' +
                          f"root = {json.dumps(str(library))}\n")
        ready = directory / "ready.json"
        command = [host, "--config", config, "--ready-file", ready]
        command_record(command)
        host_log = (directory / "console.log").open("wb")
        host_process = subprocess.Popen([str(x) for x in command], stdout=host_log, stderr=host_log)
        deadline = time.monotonic() + args.timeout
        while not ready.exists():
            if host_process.poll() is not None or time.monotonic() >= deadline:
                raise RuntimeError(f"private FogCast host did not become ready; inspect {directory / 'console.log'}")
            time.sleep(0.05)
        base = json.loads(ready.read_text())["base"]
        address = urlparse(base)
        if address.scheme != "http" or address.hostname != "127.0.0.1" or not address.port:
            raise RuntimeError("private host returned an unexpected listen URL")
        with urlopen(base + "/api/v1/games", timeout=args.timeout) as response:
            catalog = json.load(response)
        (directory / "catalog.json").write_text(json.dumps(catalog, indent=2) + "\n")
        games = catalog.get("games", [])
        if len(games) != 3:
            raise RuntimeError(f"expected 3 scanned sample files, host returned {len(games)} games")
        record["host"] = {"base": base, "guest_base": f"http://10.0.2.2:{address.port}",
                          "catalog_count": len(games), "catalog_ids": sorted(g["id"] for g in games),
                          "config_sha256": sha(config)}
        return record["host"]["guest_base"]

    def lock_disk():
        nonlocal disk_lock
        disk.parent.mkdir(parents=True, exist_ok=True)
        disk_lock = Path(str(disk) + ".lock").open("a+")
        try:
            fcntl.flock(disk_lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            disk_lock.close()
            disk_lock = None
            raise RuntimeError(f"disk is busy in another runner: {disk}") from None
        disk_lock.seek(0)
        disk_lock.truncate()
        disk_lock.write(f"pid={os.getpid()} disk={disk}\n")
        disk_lock.flush()

    def format_disk():
        fresh = not disk.exists()
        disk.parent.mkdir(parents=True, exist_ok=True)
        if fresh:
            with disk.open("xb") as stream:
                stream.truncate(128 << 20)
            if formatter := shutil.which("mkfs.fat"):
                checked("format", [formatter, "-F", "32", "-n", "FESNATIVE", disk])
            else:
                formatter = shutil.which("mformat")
                if not formatter:
                    raise RuntimeError("install dosfstools (mkfs.fat) or mtools (mformat) to create FAT32")
                checked("format", [formatter, "-i", disk, "-F", "-v", "FESNATIVE", "::"])
            record["fat_formatter"] = {"path": formatter, "sha256": sha(Path(formatter))}
            checked("mkdir-fat", ["mmd", "-i", disk, "::FES"])
        return fresh

    def prepare_disk(api_url, extra_boot=None):
        fresh = format_disk()
        if fresh:
            initial = output / "preferences-initial.json"
            data = json.dumps({"safe_area_pct": 0.05, "layout": "grid",
                               "attract_enabled": False, "home": "library"}).encode() + b"\n"
            initial.write_bytes(data.ljust(4096, b" "))
            # Stamp 1980-01-02T00:00:00Z so post-boot checks prove the guest
            # updated PREFS.JSON's FAT32 timestamp from the PL031 RTC wall clock.
            os.utime(initial, (315619200, 315619200))
            checked("write-prefs", ["mcopy", "-m", "-i", disk, initial, "::FES/PREFS.JSON"], utc=True)
        boot = output / "boot.json"
        boot_cfg = {"api_url": api_url, "api_host": urlparse(record["host"]["base"]).netloc, "input": args.input}
        if args.dhcp:
            boot_cfg["dhcp"] = True
        if extra_boot:
            boot_cfg.update(extra_boot)
        boot.write_text(json.dumps(boot_cfg) + "\n")
        checked("write-boot", ["mcopy", "-o", "-i", disk, boot, "::FES/BOOT.JSON"])
        record["disk"] = {"path": str(disk), "created": fresh, "bytes": disk.stat().st_size,
                          "before_sha256": sha(disk), "boot_config_sha256": sha(boot)}
        initial_prefs, initial_mtime = preferences("preferences-before")
        record["initial_preferences"] = initial_prefs
        record["preferences_timestamps"] = {"before_utc": initial_mtime.isoformat()}
        if fresh and initial_mtime.year != 1980:
            raise RuntimeError(f"expected seeded 1980 FAT32 timestamp before boot, got {initial_mtime.isoformat()}")
        return initial_mtime

    def ready(guest, expected):
        guest.wait(lambda text: "FES_TENFOOT_READY" in text, args.timeout, "tenfoot ready")
        text = guest.text
        for marker in ("FES_BOOT_CONFIG", "FES_STORAGE_READY", "FES_NETWORK_READY",
                       f"FES_PREFERENCES_LOADED layout={expected}"):
            if marker not in text:
                raise RuntimeError(f"missing startup evidence: {marker}")
        if args.input == "usb" and "FES_USB_READY" not in text:
            raise RuntimeError("no USB enumeration evidence")
        catalog_lines = re.findall(r"FES_CATALOG ids=(\[[^\r\n]*\])", text)
        if not catalog_lines or sorted(json.loads(catalog_lines[-1])) != record["host"]["catalog_ids"]:
            raise RuntimeError("guest catalog IDs differ from the real host scanner response")
        available = [f for f in frames(text) if f["titles"] >= 3 and f["layout"] == expected]
        if not available:
            raise RuntimeError("ready marker has no matching rendered catalog frame")
        return available[-1]

    def set_export_server(server, thread):
        nonlocal export_server, export_thread
        export_server, export_thread = server, thread

    package_sources = set()
    package_directory = None
    package_cases = []
    tenfoot_package_archives = []
    started = time.monotonic()
    try:
        record["compiler_sha256"] = sha(compiler)
        record["compiler_version"] = checked("compiler", [compiler, "version"], native=True).strip()
        if "go1.26.5 " not in record["compiler_version"]:
            raise RuntimeError("this experiment pins the TamaGo Go 1.26.5 compiler")
        record["qemu_sha256"] = sha(qemu)
        record["qemu_version"] = checked("qemu", [qemu, "--version"]).strip()
        if args.program == "tenfoot" and not args.interactive:
            tenfoot_package_archives, pkg_sources = _prepare_tenfoot_packages(ROOT)
            package_sources.update(pkg_sources)
        if args.program == "packages":
            from package_fixtures import prepare
            package_directory, package_cases, package_sources = prepare(ROOT, output)
            record["package_fixtures"] = {
                "cases": package_cases,
                "files_sha256": {p.name: sha(p) for p in sorted(package_directory.iterdir())}}
        if args.program in ("admission", "play"):
            from admission_fixtures import prepare
            record["oracle_compiler_sha256"] = sha(Path(shutil.which("c++")).resolve())
            record["oracle_compiler"] = checked("oracle-compiler", ["c++", "--version"])
            package_directory, package_cases, package_sources = prepare(ROOT, output, checked)
            record["admission_policy"] = json.loads((package_directory / "RUNTIME.JSON").read_text())
            record["admission_cases"] = package_cases
            record["linked_cases"] = json.loads((package_directory / "LINKS.JSON").read_text())
            record["oracle_sha256"] = sha(output / "admission-oracle")
            record["oracle_system_headers_sha256"] = sha(output / "oracle-system-headers.json")
            record["limitations"] = ["trusted runner-owned model policy; not authenticated admission",
                                     "C++ compatibility check is not full physical runtime admission",
                                     "DE10 fixture target, not DE25 support", "synthetic payloads, software completions",
                                     "ROM linking uses Cyclone V synthetic vectors; no FPGA programming, live GP identity or tenfoot Play"]
        target = "tenfoot" if args.program == "play" else args.program
        if args.program == "play":
            if args.input != "usb":
                raise RuntimeError("Play diagnostic requires USB input")
            record["host_go"] = checked("host-go", ["go", "version"])
            host_go = Path(checked("host-go-root", ["go", "env", "GOROOT"]).strip()) / "bin/go"
            record["host_go_sha256"] = sha(host_go)
            helper = output / "session-fixtures"
            checked("session-fixtures-build", ["env", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", host_go, "build", "-mod=readonly", "-o", helper, "./cmd/session-fixtures"])
            checked("session-fixtures", [helper, package_directory, output / "admission-oracle"])
            record["session_fixtures_sha256"] = sha(helper)
            record["model_config"] = json.loads((package_directory / "PLAY.JSON").read_text())
            package_sources.update((APP / "cmd/session-fixtures").glob("*.go"))
            record["admission_policy"] = json.loads((package_directory / "RUNTIME.JSON").read_text())
        deps = checked("packages", [compiler, "list", "-deps", "-json", "-mod=readonly",
                                    "./cmd/" + target], native=True)
        files = {APP / name for name in ("go.mod", "go.sum", "run.py", "run_args.py", "run_suites.py", "host_support.py", "package_fixtures.py", "admission_fixtures.py", "play_support.py", "toolchain.lock.toml")}
        files.update(package_sources)
        modules = {}
        for package in objects(deps):
            if module := package.get("Module"):
                modules[module["Path"]] = module
            directory = Path(package["Dir"])
            if directory.is_relative_to(ROOT):
                for field in ("GoFiles", "CgoFiles", "CFiles", "HFiles", "SFiles", "EmbedFiles"):
                    files.update(directory / f for f in package.get(field, []))
        record["modules"] = modules
        record["source_sha256"] = {str(p.relative_to(ROOT)): sha(p) for p in sorted(files)}
        elf = output / (args.program + ".elf")
        checked("build", [compiler, "build", "-mod=readonly", "-trimpath", "-ldflags",
                           "-T 0x40020000 -R 0x1000", "-o", elf, "./cmd/" + target], native=True)
        record["elf_sha256"], record["elf_bytes"] = sha(elf), elf.stat().st_size
        data = elf.read_bytes()
        if data[:6] != b"\x7fELF\x02\x01" or struct.unpack_from("<H", data, 18)[0] != 183:
            raise RuntimeError("expected a little-endian AArch64 ELF")
        phoff = struct.unpack_from("<Q", data, 32)[0]
        phsize, phcount = struct.unpack_from("<HH", data, 54)
        if any(struct.unpack_from("<I", data, phoff + n * phsize)[0] == 3 for n in range(phcount)):
            raise RuntimeError("bare-metal image unexpectedly has an ELF interpreter")
        record.update(elf_machine="AArch64", elf_interpreter=None)
        checked("image-go-version", [compiler, "version", "-m", elf], native=True)
        display = args.display or ("sdl" if args.interactive else "none")
        ctx = RunContext(
            args=args, output=output, disk=disk, elf=elf, display=display, qemu=qemu,
            record=record, sha=sha, checked=checked, command_record=command_record,
            lock_disk=lock_disk, format_disk=format_disk, prepare_disk=prepare_disk,
            prepare_host=prepare_host, preferences=preferences, ready=ready,
            free_tcp_port=_free_tcp_port, layout_next=LAYOUT_NEXT,
            package_directory=package_directory, package_cases=package_cases,
            tenfoot_package_archives=tenfoot_package_archives,
            set_export_server=set_export_server,
        )
        PROGRAM_RUNNERS[args.program](ctx)
        if any(sha(ROOT / path) != digest for path, digest in record["source_sha256"].items()):
            raise RuntimeError("source changed during build/run; repeat when edits finish")
        record["status"] = "interactive-completed" if args.interactive else "passed"
        print(f"FES_NATIVE_{args.program.upper()} {record['status'].upper()}")
        print(output / "result.json")
    except (OSError, RuntimeError, ValueError, subprocess.SubprocessError, KeyboardInterrupt) as exc:
        record.update(status="failed", error=str(exc) or type(exc).__name__)
        print(record["error"], file=sys.stderr)
        return 1
    finally:
        if export_server is not None:
            export_server.shutdown()
            export_server.server_close()
        if export_thread is not None:
            export_thread.join(timeout=3)
        stop(host_process)
        if host_log is not None:
            host_log.close()
        if disk_lock is not None:
            disk_lock.close()
        record["elapsed_seconds"] = time.monotonic() - started
        save()
    return 0


if __name__ == "__main__":
    sys.exit(main())
