"""Per-program QEMU test suite runners for platform/embedded/fesos/run.py."""
import contextlib
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import hashlib
import http.server
import json
from pathlib import Path
import re
import secrets
import socket
import threading
import time
from urllib.error import HTTPError
from urllib.parse import unquote, urlparse
from urllib.request import Request, urlopen

from host_support import Guest, LocalDNSServer, LocalSNTPServer, frames, network_catalog


@dataclass
class RunContext:
    args: object
    output: Path
    disk: Path
    elf: Path
    display: str
    qemu: Path
    record: dict
    sha: object
    checked: object
    command_record: object
    lock_disk: object
    format_disk: object
    prepare_disk: object
    prepare_host: object
    preferences: object
    ready: object
    free_tcp_port: object
    package_directory: object
    package_cases: list
    tenfoot_package_archives: list
    set_export_server: object


def run_simple_program(ctx):
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    if args.program == "storage":
        ctx.lock_disk()
        record["disk"] = {"path": str(disk), "before_sha256": ctx.sha(disk)}
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record,
               disk=disk if args.program == "storage" else None, display=ctx.display,
               smp=4 if args.program == "smp" else 1) as guest:
        marker = {
            "probe": "FES_NATIVE_GO_PROBE PASS",
            "mapcheck": "FES_NATIVE_CPU_MAP PASS",
            "smp": "FES_SMP_PROBE PASS",
            "fabric": "FES_FABRIC_MODEL PASS",
            "storage": "FES_STORAGE_PROBE PASS",
        }[args.program]
        guest.wait(lambda text: marker in text, args.timeout, "diagnostic completion")
        if args.program == "probe":
            rtc_rows = re.findall(
                r"^PASS rtc pl031 rev=(\d+) utc=(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)\r?$",
                guest.text,
                re.MULTILINE,
            )
            if len(rtc_rows) != 1:
                raise RuntimeError("probe output is missing PL031 RTC observation")
            rtc_rev, rtc_utc = int(rtc_rows[0][0]), rtc_rows[0][1]
            if int(rtc_utc[:4]) < 2020:
                raise RuntimeError(f"PL031 RTC reported implausible UTC timestamp: {rtc_utc}")
            record["rtc_observation"] = {"controller": "pl031", "revision": rtc_rev, "utc": rtc_utc}
        if args.program == "mapcheck":
            pattern = (r"FES_NATIVE_CPU_MAP PASS el=1 sctlr=([0-9a-f]{1,16}) tcr=200003519 root=40004000 mair=44ff00 "
                       r"mmfr0=([0-9a-f]{1,16}) mpidr=([0-9a-f]{1,16}) reads=([0-9]{1,5}) translations=([0-9]{1,5}) "
                       r"bytes=402653188 descriptor_sha256=([0-9a-f]{64}) mapping_only=1\r?\n")
            guest.wait(lambda text: re.search(pattern, text) is not None, args.timeout,
                       "complete native CPU mapping observation")
            rows = re.findall(pattern, guest.text)
            if len(rows) != 1 or any(int(rows[0][i]) <= 0 for i in (3, 4)) or int(rows[0][5], 16) == 0:
                raise RuntimeError("native CPU mapping observation is incomplete or differs from the QEMU contract")
            record["cpu_mapping_observation"] = {
                "sctlr": int(rows[0][0], 16), "mmfr0": int(rows[0][1], 16),
                "mpidr": int(rows[0][2], 16), "table_reads": int(rows[0][3]),
                "translations": int(rows[0][4]), "descriptor_sha256": rows[0][5],
                "mapping_only": True, "physical_admission": False,
            }
        if args.program == "smp":
            pattern = r"FES_SMP_PROBE PASS workers=([0-9]+) jobs=([0-9]+)\r?\n"
            guest.wait(lambda text: re.search(pattern, text) is not None, args.timeout,
                       "complete native SMP worker observation")
            rows = re.findall(pattern, guest.text)
            if len(rows) != 1 or int(rows[0][0]) != 3 or int(rows[0][1]) < 3:
                raise RuntimeError(f"native SMP probe observation unexpected: {guest.text}")
            record["smp_observation"] = {
                "workers": int(rows[0][0]),
                "jobs": int(rows[0][1]),
            }
    if args.program == "storage":
        record["disk"]["after_sha256"] = ctx.sha(disk)
        if record["disk"]["before_sha256"] != record["disk"]["after_sha256"]:
            raise RuntimeError("read-only storage probe changed its disk")
    record["termination"] = "runner stopped its QEMU process after probe marker"


def run_display_program(ctx):
    args, output, record = ctx.args, ctx.output, ctx.record
    captures = []
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record,
               display=ctx.display, video=True) as guest:
        guest.wait(lambda text: "FES_DISPLAY_PROBE_READY frame=1" in text, args.timeout, "first scanout frame")
        captures.append(guest.screenshot("bars"))
        guest.send(b"n")
        guest.wait(lambda text: "FES_DISPLAY_PROBE PASS frame=2" in text, args.timeout, "second scanout frame")
        captures.append(guest.screenshot("inverted"))
    colors = ((255, 0, 0), (0, 255, 0), (0, 0, 255), (255, 255, 255))
    for number, capture in enumerate(captures):
        raw = (output / capture["ppm_path"]).read_bytes().split(b"\n", 3)
        if len(raw) != 4 or raw[:3] != [b"P6", b"1280 720", b"255"]:
            raise RuntimeError("display probe capture geometry differs")
        row = b"".join(bytes(255 - c if number else c for c in rgb) * 320 for rgb in colors)
        if raw[3] != row * 720:
            raise RuntimeError("display probe pixel order/content differs")
    record["screenshots"] = captures
    record["display_checks"] = "two actual QEMU scanout frames match every expected RGB pixel"
    record["termination"] = "runner stopped QEMU after copies; no display drain or guest shutdown proof"


def run_programfetch_program(ctx):
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    record["limitations"] = [
        "QEMU VirtIO and Lneto HTTP, not physical Ethernet",
        "content verification only; no compiled-platform admission or FPGA activation",
        "read-only FAT input; no package installation or physical SD writes",
        "network cancellation supplies no DMA containment",
    ]
    export = args.export_root.resolve(strict=True)
    selections = json.loads((export / "FES/CORESEL.JSN").read_bytes())
    catalog = json.loads((export / "FES/UI.JSON").read_bytes())
    chosen = [entry for entry in catalog["entries"] if entry["id"] == args.program_id]
    if len(chosen) != 1:
        raise ValueError("program ID must select exactly one export entry")
    choice = selections["programs"][chosen[0]["program"]]
    names = {"FES/CORESEL.JSN", "FES/UI.JSON", choice["path"], choice["metadata_path"]}
    names.update(source["path"] for source in choice.get("sources", []))
    if choice.get("tape"):
        names.add(choice["tape"]["path"])
    files = {}
    for name in sorted(names):
        candidate = export / name
        if (not isinstance(name, str) or Path(name).is_absolute()
                or any(part in ("", ".", "..") for part in name.split("/"))
                or candidate.is_symlink() or not candidate.resolve(strict=True).is_relative_to(export)
                or not candidate.is_file() or candidate.stat().st_size > 64 << 20):
            raise ValueError("invalid bounded export file")
        files[name] = candidate.read_bytes()
    requests = []

    class ExportHandler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            name = unquote(urlparse(self.path).path).removeprefix("/")
            if name not in files:
                self.send_error(404)
                return
            requests.append(name)
            data = files[name]
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *unused):
            pass

    export_server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ExportHandler)
    export_thread = threading.Thread(target=export_server.serve_forever, daemon=True)
    export_thread.start()
    ctx.set_export_server(export_server, export_thread)
    guest_source = "http://10.0.2.2:" + str(export_server.server_port)
    ctx.lock_disk()
    ctx.format_disk()
    boot = output / "boot.json"
    boot.write_text(json.dumps({"program_source": guest_source, "program_id": args.program_id}) + "\n")
    ctx.checked("write-boot", ["mcopy", "-i", disk, boot, "::FES/BOOT.JSON"])
    before = ctx.sha(disk)
    record["export"] = {
        "root": str(export),
        "files_sha256": {name: hashlib.sha256(data).hexdigest() for name, data in files.items()},
        "guest_source": guest_source,
        "id": args.program_id,
    }
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, disk=disk, display=ctx.display) as guest:
        guest.wait(lambda text: len(re.findall(r"^FES_PROGRAM_DOWNLOAD PASS ([^\r\n]+)\r?\n", text, re.MULTILINE)) == 1,
                   args.timeout, "native program download")
        observed = json.loads(re.findall(r"^FES_PROGRAM_DOWNLOAD PASS ([^\r\n]+)\r?\n", guest.text, re.MULTILINE)[0])
        expected = {
            "id": args.program_id, "package_id": choice["package_id"],
            "build_id": json.loads(files[choice["metadata_path"]])["build_id"],
            "metadata_sha256": choice["metadata_sha256"],
            "rom_receipt_sha256": choice.get("rom_receipt_sha256", ""),
            "tape_sha256": choice.get("tape", {}).get("sha256", ""),
        }
        if any(observed[key] != value for key, value in expected.items()):
            raise RuntimeError("download identity differs from selected export")
        guest.wait(lambda text: "FES_PROGRAM_DOWNLOAD_SCOPE content_only=1 platform_admission=0 storage_writes=0 hardware=0 " in text,
                   args.timeout, "download scope")
        record["download"] = observed
    record["export"]["requests"] = requests
    if set(requests) != names or len(requests) != len(names):
        raise RuntimeError("export file request set differs")
    if any(hashlib.sha256((export / name).read_bytes()).hexdigest() != record["export"]["files_sha256"][name] for name in files):
        raise RuntimeError("source export changed")
    record["disk"] = {"path": str(disk), "before_sha256": before, "after_sha256": ctx.sha(disk)}
    if ctx.sha(disk) != before:
        raise RuntimeError("network delivery changed its read-only disk")
    record["termination"] = "runner stopped QEMU after content-only HTTP download; no installation or FPGA activation"


def run_network_program(ctx):
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    ctx.lock_disk()
    with contextlib.ExitStack() as stack:
        extra_boot = None
        dns_srv = sntp_srv = None
        if args.dhcp:
            dns_srv = stack.enter_context(LocalDNSServer({"fes-host.local": "10.0.2.2"}))
            sntp_srv = stack.enter_context(LocalSNTPServer())
            extra_boot = {
                "dns_host": "fes-host.local",
                "dns_server": "10.0.2.2",
                "dns_port": dns_srv.port,
                "sntp_server": "10.0.2.2",
                "sntp_port": sntp_srv.port,
            }
        ctx.prepare_disk(ctx.prepare_host(), extra_boot=extra_boot)
        before = ctx.sha(disk)
        record["dhcp"] = bool(args.dhcp)
        boot_started = time.time()
        with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, disk=disk, display=ctx.display) as guest:
            guest.wait(lambda text: network_catalog(text) is not None, args.timeout, "HTTP catalog probe")
            boot_finished = time.time()
            ids = network_catalog(guest.text)
            if sorted(ids) != record["host"]["catalog_ids"]:
                raise RuntimeError("network probe catalog differs from private host")
            if args.dhcp:
                dhcp_rows = re.findall(
                    r"^FES_NETWORK_DHCP address=(\S+) gateway=(\S+) server=(\S+) lease_s=(\d+) dns=(\S+)\r?$",
                    guest.text,
                    re.MULTILINE,
                )
                if len(dhcp_rows) != 1:
                    raise RuntimeError("DHCP network probe is missing FES_NETWORK_DHCP lease evidence")
                addr, gw, srv, lease_s, dns = dhcp_rows[0]
                if int(lease_s) <= 0:
                    raise RuntimeError(f"DHCP network probe reported non-positive lease duration: {lease_s}")
                record["dhcp_lease"] = {
                    "address": addr,
                    "gateway": gw,
                    "server": srv,
                    "lease_seconds": int(lease_s),
                    "dns": [] if dns == "none" else dns.split(","),
                }

                renew_rows = re.findall(
                    r"^FES_NETWORK_DHCP_RENEW address=(\S+) gateway=(\S+) server=(\S+) lease_s=(\d+)\r?$",
                    guest.text,
                    re.MULTILINE,
                )
                if len(renew_rows) != 1:
                    raise RuntimeError("DHCP network probe is missing FES_NETWORK_DHCP_RENEW evidence")
                r_addr, r_gw, r_srv, r_lease_s = renew_rows[0]
                if r_addr != addr or r_gw != gw or int(r_lease_s) <= 0:
                    raise RuntimeError(f"DHCP renewal evidence inconsistent: {renew_rows[0]}")
                record["dhcp_renew"] = {
                    "address": r_addr,
                    "gateway": r_gw,
                    "server": r_srv,
                    "lease_seconds": int(r_lease_s),
                }

                dns_rows = re.findall(
                    r"^FES_NETWORK_DNS host=(\S+) ip=(\S+)\r?$",
                    guest.text,
                    re.MULTILINE,
                )
                if len(dns_rows) != 1:
                    raise RuntimeError("DHCP network probe is missing FES_NETWORK_DNS evidence")
                dns_host, dns_ip = dns_rows[0]
                if dns_host != "fes-host.local" or dns_ip != "10.0.2.2":
                    raise RuntimeError(f"unexpected DNS resolution result: {dns_rows[0]}")
                dns_queries = dns_srv.queries
                if "fes-host.local" not in dns_queries:
                    raise RuntimeError(f"local DNS server did not observe query for fes-host.local: {dns_queries}")
                record["dns"] = {
                    "host": dns_host,
                    "ip": dns_ip,
                    "host_queries": len(dns_queries),
                }

                sntp_rows = re.findall(
                    r"^FES_NETWORK_SNTP server=(\S+) stratum=(\d+) unix=(\d+) rtt_ms=(\d+)\r?$",
                    guest.text,
                    re.MULTILINE,
                )
                if len(sntp_rows) != 1:
                    raise RuntimeError("DHCP network probe is missing FES_NETWORK_SNTP evidence")
                s_srv, s_stratum, s_unix, s_rtt_ms = sntp_rows[0]
                s_stratum_i, s_unix_i, s_rtt_i = int(s_stratum), int(s_unix), int(s_rtt_ms)
                if s_srv != "10.0.2.2" or s_stratum_i != 1:
                    raise RuntimeError(f"unexpected SNTP server/stratum: {sntp_rows[0]}")
                if s_unix_i < int(boot_started) - 5 or s_unix_i > int(boot_finished) + 10:
                    raise RuntimeError(
                        f"SNTP unix time {s_unix_i} outside boot window [{int(boot_started) - 5}, {int(boot_finished) + 10}]"
                    )
                sntp_reqs = sntp_srv.requests
                if sntp_reqs < 1:
                    raise RuntimeError("local SNTP server observed zero guest requests")
                record["sntp"] = {
                    "server": s_srv,
                    "stratum": s_stratum_i,
                    "unix": s_unix_i,
                    "rtt_ms": s_rtt_i,
                    "host_requests": sntp_reqs,
                }
    record["disk"] = {"path": str(disk), "before_sha256": before, "after_sha256": ctx.sha(disk)}
    if before != ctx.sha(disk):
        raise RuntimeError("read-only network probe changed its disk")
    record["termination"] = "runner stopped QEMU after actual IPv4/TCP/HTTP catalog; not guest shutdown"


def run_keyboard_program(ctx):
    args, output, record = ctx.args, ctx.output, ctx.record
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, usb=True, display=ctx.display) as guest:
        guest.wait(lambda text: "FES_KEYBOARD_READY" in text, args.timeout, "keyboard initialization")
        guest.press("a")
        guest.wait(lambda text: "FES_KEYBOARD_EVENT key=a" in text, args.timeout, "USB keyboard input")
    record["termination"] = "runner stopped QEMU after actual USB/HID input; not guest shutdown"


def run_play_program(ctx):
    from play_support import exercise
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    ctx.lock_disk()
    if not ctx.format_disk():
        raise RuntimeError("Play diagnostic refuses an existing disk")
    for path in sorted(ctx.package_directory.iterdir()):
        ctx.checked("copy-" + path.name, ["mcopy", "-i", disk, path, "::FES/" + path.name])
    initial = output / "preferences-initial.json"
    initial.write_bytes(json.dumps({"attract_enabled": False}).encode().ljust(4096, b" "))
    ctx.checked("write-prefs", ["mcopy", "-i", disk, initial, "::FES/PREFS.JSON"])
    boot = output / "boot.json"
    boot.write_text(json.dumps({"model": True, "input": "usb"}) + "\n")
    ctx.checked("write-boot", ["mcopy", "-i", disk, boot, "::FES/BOOT.JSON"])
    before = ctx.sha(disk)
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, disk=disk, usb=True, display=ctx.display) as guest:
        # Case labels are diagnostic expectations, not product API.
        entries = record["model_config"]["entries"]
        record["play_results"], record["screenshots"] = exercise(guest, entries, args.timeout)
    record["disk"] = {"path": str(disk), "before_sha256": before, "after_sha256": ctx.sha(disk)}
    if record["disk"]["before_sha256"] != record["disk"]["after_sha256"]:
        raise RuntimeError("Play diagnostic changed the input FAT32 image")
    record["termination"] = "tenfoot quit and model closed before runner reaped QEMU"
    record["limitations"] = ["software model sessions, no emulated game or physical programming", "Cyclone V synthetic vectors; no DE25 acceptance", "in-process model catalog, not production host/target orchestration", "no power-loss durability or hardware DMA proof"]


def run_packages_or_admission_program(ctx):
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    ctx.lock_disk()
    if not ctx.format_disk():
        raise RuntimeError("package diagnostics refuse an existing disk")
    for path in sorted(ctx.package_directory.iterdir()):
        ctx.checked("copy-" + path.name, ["mcopy", "-i", disk, path, "::FES/" + path.name])
    before = ctx.sha(disk)
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, disk=disk, ui=False) as guest:
        if args.program == "admission":
            guest.wait(lambda text: "FES_NATIVE_ADMISSION PASS" in text, args.timeout, "model runtime admission")
            observed = [json.loads(line) for line in re.findall(r"FES_ADMISSION_CASE ([^\r\n]+)", guest.text)]
            expected = [{"name": c["name"], "package_id": c["package_id"], "code": c["expected"],
                         "owner_unchanged": c["expected"] != "none",
                         "native_compatibility_code": c["runtime_code"]} for c in ctx.package_cases]
            if observed != expected:
                raise RuntimeError("guest admission decisions differ from fixture expectations")
            record["admission_results"] = observed
            marker = f"FES_NATIVE_CONTRACT_COMPATIBILITY PASS cases={len(ctx.package_cases)} linked={len(record['linked_cases'])} physical_activation=unavailable"
            if marker not in guest.text:
                raise RuntimeError("guest did not complete native contract compatibility checks")
            record["native_compatibility_checked"] = True
            linked = [json.loads(line) for line in re.findall(r"FES_ROM_LINK_CASE ([^\r\n]+)", guest.text)]
            projection = [{k: c[k] for k in ("name", "package_id", "programmed_sha256", "programmed_size")} for c in linked]
            expected_linked = [{k: c[k] for k in ("name", "package_id", "programmed_sha256", "programmed_size")} for c in record["linked_cases"]]
            if projection != expected_linked or any(not re.fullmatch("[0-9a-f]{64}", c["receipt_sha256"]) for c in linked) or "FES_RETAINED_ROM_LINKS PASS" not in guest.text:
                raise RuntimeError("guest retained linking differs from Mistral oracle")
            record["linked_results"] = linked
        else:
            guest.wait(lambda text: "FES_NATIVE_PACKAGES PASS" in text, args.timeout, "package inspection")
            observed = [json.loads(line) for line in re.findall(r"FES_PACKAGE_CASE ([^\r\n]+)", guest.text)]
            expected = [{"name": c["name"], "accepted": c["valid"], "package_id": c["package_id"] if c["valid"] else ""}
                        for c in ctx.package_cases]
            projection = [{k: c[k] for k in ("name", "accepted", "package_id")} for c in observed]
            if projection != expected or "FES_PACKAGE_SOURCE_MUTATION PASS" not in guest.text:
                raise RuntimeError("guest package results differ from the shared corpus")
            record["package_results"] = observed
    after = ctx.sha(disk)
    if before != after:
        raise RuntimeError("package diagnostic changed the final FAT32 disk")
    record["disk"] = {"path": str(disk), "before_sha256": before, "after_sha256": after}
    record["termination"] = "runner quit QEMU after package diagnostic; no FPGA programming"


def _exercise_tenfoot_agent(ctx, guest, agent_host_port, agent_target_id, agent_token):
    args, record = ctx.args, ctx.record
    if "FES_AGENT_READY " not in guest.text:
        raise RuntimeError("missing tenfoot agent startup marker: FES_AGENT_READY")
    if "FES_OTA_READY " not in guest.text:
        raise RuntimeError("missing tenfoot OTA startup marker: FES_OTA_READY")
    if "FES_PACKAGES_READY " not in guest.text:
        raise RuntimeError("missing tenfoot package-store startup marker: FES_PACKAGES_READY")
    agent_base = f"http://127.0.0.1:{agent_host_port}"
    def read_agent(path, port=agent_host_port):
        req = Request(f"http://127.0.0.1:{port}" + path,
                      headers={"Authorization": "Bearer " + agent_token})
        with urlopen(req, timeout=args.timeout) as response:
            return json.load(response)
    with urlopen(f"{agent_base}/v1/health", timeout=args.timeout) as resp:
        public_health = json.load(resp)
    if public_health.get("target_id") or public_health.get("boot_id"):
        raise RuntimeError("public health exposed the target or boot identity")
    try:
        with urlopen(f"{agent_base}/v1/kit/lease", timeout=args.timeout):
            raise RuntimeError("guest agent accepted an anonymous lease read")
    except HTTPError as err:
        if err.code != 401:
            raise
    agent_health = read_agent("/v1/health")
    if (not agent_health.get("ready") or agent_health.get("target_id") != agent_target_id or
            agent_health.get("api_version") != "v1" or not agent_health.get("boot_id")):
        raise RuntimeError(f"unexpected guest agent /v1/health: {agent_health}")
    lease_status = read_agent("/v1/kit/lease")
    if lease_status.get("state") != "blocked" or not lease_status.get("reason"):
        raise RuntimeError("network-only frontend must report local execution unavailable")
    agent_status = read_agent("/v1/status")
    if agent_status.get("state") != "idle":
        raise RuntimeError(f"unexpected guest agent /v1/status: {agent_status}")
    diag_deadline = time.monotonic() + min(5.0, args.timeout)
    agent_diag = {}
    while True:
        agent_diag = read_agent("/v1/diagnostics")
        if agent_diag.get("mdns", {}).get("announcements", 0) >= 1:
            break
        if time.monotonic() >= diag_deadline:
            raise RuntimeError(f"guest agent did not emit mDNS announcement: {agent_diag}")
        time.sleep(0.1)
    ota_initial = read_agent("/v1/ota")
    initial_slot = ota_initial.get("active_slot")
    if ota_initial.get("phase") != "idle" or initial_slot not in ("A", "B"):
        raise RuntimeError(f"unexpected guest /v1/ota initial state: {ota_initial}")
    if agent_diag.get("ota", {}).get("active_slot") != initial_slot:
        raise RuntimeError(f"guest /v1/diagnostics missing matching ota state: {agent_diag}")
    if agent_diag.get("storage", {}).get("sectors", 0) <= 0 or agent_diag.get("storage", {}).get("read_ops", 0) < 1:
        raise RuntimeError(f"guest /v1/diagnostics missing storage telemetry: {agent_diag}")
    if agent_diag.get("clock", {}).get("synced") is not True or agent_diag.get("clock", {}).get("sync_count", 0) < 1:
        raise RuntimeError(f"guest /v1/diagnostics missing synced clock telemetry: {agent_diag}")
    if agent_diag.get("irq", {}).get("lines", 0) <= 0:
        raise RuntimeError(f"guest /v1/diagnostics missing IRQ telemetry: {agent_diag}")
    target_slot = "B" if initial_slot == "A" else "A"
    ota_payload = b"FES-FESOS-OTA-V2" * 256
    ota_sha = hashlib.sha256(ota_payload).hexdigest()
    stage_req = Request(
        f"{agent_base}/v1/ota/stage",
        data=ota_payload,
        method="POST",
        headers={
            "Authorization": "Bearer " + agent_token,
            "Content-Type": "application/octet-stream",
            "X-OTA-Version": "2.0.0-qemu",
            "X-OTA-Target": "qemu",
            "X-OTA-SHA256": ota_sha,
        },
    )
    with urlopen(stage_req, timeout=args.timeout) as resp:
        ota_staged = json.load(resp)
    if (ota_staged.get("state", {}).get("phase") != "staged" or
            ota_staged.get("state", {}).get("pending_slot") != target_slot):
        raise RuntimeError(f"unexpected guest /v1/ota/stage response: {ota_staged}")
    activate_req = Request(f"{agent_base}/v1/ota/activate", data=b"", method="POST",
                           headers={"Authorization": "Bearer " + agent_token})
    with urlopen(activate_req, timeout=args.timeout) as resp:
        ota_activated = json.load(resp)
    if (ota_activated.get("phase") != "pending" or
            ota_activated.get("pending_slot") != target_slot or
            ota_activated.get("tries_remaining") != 3):
        raise RuntimeError(f"unexpected guest /v1/ota/activate response: {ota_activated}")
    (_, pkg_a_id, pkg_a_bytes), (_, pkg_b_id, pkg_b_bytes) = ctx.tenfoot_package_archives
    with urlopen(Request(f"{agent_base}/v1/core-packages",
                         headers={"Authorization": "Bearer " + agent_token}), timeout=args.timeout) as resp:
        pkgs_initial = json.load(resp)
    existing_pkg_ids = {p["package_id"] for p in pkgs_initial.get("packages", [])}
    current_pkg_sel = next(
        (s["package_id"] for s in pkgs_initial.get("selections", []) if s.get("core_id") == "fes.pong"),
        "",
    )
    pkg_a_req = Request(
        f"{agent_base}/v1/core-packages",
        data=pkg_a_bytes,
        method="POST",
        headers={"Authorization": "Bearer " + agent_token,
                 "Content-Type": "application/octet-stream"},
    )
    with urlopen(pkg_a_req, timeout=args.timeout) as resp:
        pkg_a_status = resp.status
        pkg_a_install = json.load(resp)
    expected_a_status = 200 if pkg_a_id in existing_pkg_ids else 201
    if (pkg_a_status != expected_a_status or
            pkg_a_install.get("created") is not (pkg_a_id not in existing_pkg_ids) or
            pkg_a_install.get("package", {}).get("package_id") != pkg_a_id):
        raise RuntimeError(f"unexpected guest POST /v1/core-packages (pkgA) result: status={pkg_a_status} body={pkg_a_install}")
    with urlopen(pkg_a_req, timeout=args.timeout) as resp:
        pkg_a_repeat = json.load(resp)
        if resp.status != 200 or pkg_a_repeat.get("created") is not False:
            raise RuntimeError(f"expected idempotent 200 created=false on repeat upload: {pkg_a_repeat}")
    pkg_b_req = Request(
        f"{agent_base}/v1/core-packages",
        data=pkg_b_bytes,
        method="POST",
        headers={"Authorization": "Bearer " + agent_token,
                 "Content-Type": "application/octet-stream"},
    )
    with urlopen(pkg_b_req, timeout=args.timeout) as resp:
        pkg_b_install = json.load(resp)
    if pkg_b_install.get("package", {}).get("package_id") != pkg_b_id:
        raise RuntimeError(f"unexpected guest POST /v1/core-packages (pkgB) result: {pkg_b_install}")
    target_pkg_id = pkg_b_id if current_pkg_sel == pkg_a_id else pkg_a_id
    target_pkg_bytes = pkg_b_bytes if target_pkg_id == pkg_b_id else pkg_a_bytes
    target_pkg_sha = hashlib.sha256(target_pkg_bytes).hexdigest()
    stale_expected = "0" * 64 if current_pkg_sel != "0" * 64 else "f" * 64
    stale_sel_req = Request(
        f"{agent_base}/v1/core-selections/fes.pong",
        data=json.dumps({"expected_package_id": stale_expected, "package_id": target_pkg_id}).encode(),
        method="PUT",
        headers={"Authorization": "Bearer " + agent_token,
                 "Content-Type": "application/json"},
    )
    try:
        with urlopen(stale_sel_req, timeout=args.timeout):
            raise RuntimeError("expected HTTP 409 conflict on stale core selection update")
    except HTTPError as err:
        err_body = json.loads(err.read().decode())
        if err.code != 409 or err_body.get("error", {}).get("code") != "CORE_SELECTION_CONFLICT":
            raise RuntimeError(f"unexpected stale core selection error: status={err.code} body={err_body}") from None
    cas_sel_req = Request(
        f"{agent_base}/v1/core-selections/fes.pong",
        data=json.dumps({"expected_package_id": current_pkg_sel, "package_id": target_pkg_id}).encode(),
        method="PUT",
        headers={"Authorization": "Bearer " + agent_token,
                 "Content-Type": "application/json"},
    )
    with urlopen(cas_sel_req, timeout=args.timeout) as resp:
        sel_updated = json.load(resp)
    if sel_updated != {"core_id": "fes.pong", "package_id": target_pkg_id}:
        raise RuntimeError(f"unexpected PUT /v1/core-selections response: {sel_updated}")
    pkg_diag = read_agent("/v1/diagnostics")
    pkg_stats = pkg_diag.get("packages") or {}
    if (pkg_stats.get("packages", 0) < 2 or
            pkg_stats.get("selections", 0) < 1 or
            pkg_stats.get("stored_bytes", 0) < len(pkg_a_bytes) + len(pkg_b_bytes)):
        raise RuntimeError(f"unexpected package-store telemetry in /v1/diagnostics: {pkg_diag}")
    record["agent_http"] = {
        "health": agent_health,
        "lease": lease_status,
        "status": agent_status,
        "diagnostics": agent_diag,
    }
    record["agent_packages_boot1"] = {
        "package_a_id": pkg_a_id,
        "package_b_id": pkg_b_id,
        "selected_package_id": target_pkg_id,
        "diagnostics_packages": pkg_stats,
    }
    record["agent_ota_boot1"] = {
        "initial": ota_initial,
        "staged": ota_staged,
        "activated": ota_activated,
    }
    return initial_slot, target_slot, ota_sha, pkg_a_id, pkg_b_id, target_pkg_id, target_pkg_sha


def run_tenfoot_program(ctx):
    args, output, disk, record = ctx.args, ctx.output, ctx.disk, ctx.record
    ctx.lock_disk()
    agent_target_id = "11111111-2222-4333-8444-555555555555"
    agent_token = secrets.token_urlsafe(32)
    ssh_password = secrets.token_urlsafe(24)
    agent_boot = {
        "agent_port": 8080,
        "agent_target_id": agent_target_id,
        "agent_token": agent_token,
        "agent_mdns": True,
        "agent_instance": "FES-QEMU",
        "agent_host": "fes-qemu.local",
        "agent_ota": True,
        "agent_packages": True,
        "ssh_port": 2222,
        "ssh_username": "fes",
        "ssh_password": ssh_password,
        "ssh_allow_fallback_entropy": True,
    }
    initial_mtime = ctx.prepare_disk(ctx.prepare_host(), extra_boot=agent_boot)
    # The persisted setting this check changes is the safe area, in
    # thousandths: "=" widens it by 5 and "-" narrows it (0 to 200).
    initial = round(float(record["initial_preferences"].get("safe_area_pct", 0.05)) * 1000)
    nudge_key, expected = ("equal", initial + 5) if initial + 5 <= 200 else ("minus", initial - 5)
    screenshots = record["screenshots"] = []
    boot_started = datetime.now(timezone.utc)
    with contextlib.ExitStack() as port_holds:
        def _reserve_port():
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            s.bind(("127.0.0.1", 0))
            port_holds.enter_context(s)
            return s.getsockname()[1]
        agent_host_port = _reserve_port()
        ssh_host_port = _reserve_port()
    def read_agent(path, port=agent_host_port):
        req = Request(f"http://127.0.0.1:{port}" + path,
                      headers={"Authorization": "Bearer " + agent_token})
        with urlopen(req, timeout=args.timeout) as response:
            return json.load(response)
    initial_slot = "A"
    target_slot = "B"
    ota_sha = ""
    pkg_a_id = pkg_b_id = target_pkg_id = target_pkg_sha = ""
    with Guest(ctx.qemu, ctx.elf, output / "boot-1", ctx.command_record, disk=disk, display=ctx.display,
               usb=args.input == "usb",
               hostfwd=[f"tcp:127.0.0.1:{agent_host_port}-:8080", f"tcp:127.0.0.1:{ssh_host_port}-:2222"]) as guest:
        first = ctx.ready(guest, initial)
        guest.wait(lambda text: "FES_SSH_READY " in text, args.timeout, "SSH server ready")
        screenshots.append(guest.screenshot("initial"))
        if args.interactive:
            print(f"Agent HTTP forwarded at http://127.0.0.1:{agent_host_port}/v1/health", flush=True)
            print(f"SSH forwarded at ssh -p {ssh_host_port} fes@127.0.0.1", flush=True)
            print(f"Screenshot: {output / screenshots[-1]['path']}", flush=True)
            guest.interactive()
            screenshots.append(guest.screenshot("final"))
        else:
            initial_slot, target_slot, ota_sha, pkg_a_id, pkg_b_id, target_pkg_id, target_pkg_sha = _exercise_tenfoot_agent(
                ctx, guest, agent_host_port, agent_target_id, agent_token)
            ssh_env = {
                "GOWORK": "off",
                "FES_LIVE_SSH_ADDR": f"127.0.0.1:{ssh_host_port}",
                "FES_LIVE_SSH_USER": "fes",
                "FES_LIVE_SSH_PASS": ssh_password,
            }
            ctx.checked("live-ssh-check",
                        ["go", "test", "-v", "-count=1", "-timeout", "25s", "-run", "^TestLiveSSH$", "./sshd"],
                        extra_env=ssh_env)
            record["ssh"] = {"port": 2222, "host_port": ssh_host_port, "live_check": "passed"}
            if args.input == "uart":
                guest.wait(lambda text: "FES_LOCAL_SHELL_READY trigger=ctrl-]" in text, args.timeout, "local UART shell ready")
                guest.serial.sendall(b"\x1d")
                guest.wait(lambda text: "FES_LOCAL_SHELL_ENTER" in text and "local@" in text, args.timeout, "local UART shell prompt")
                for cmd, marker in (
                    (b"uname\r", "FesOS "),
                    (b"ls /FES\r", "BOOT.JSON"),
                    (b"fsck fat\r", "FAT32 (/):"),
                    (b"find /FES -name \"*.JSON\"\r", "/FES/BOOT.JSON"),
                    (b"grep -i input /FES/BOOT.JSON\r", "input"),
                    (b"du -s /FES\r", "/FES"),
                    (b"screenshot /FES/QSHOT.PNG\r", "saved /FES/QSHOT.PNG"),
                    (b"hexdump -n 8 /FES/QSHOT.PNG\r", "89 50 4e 47"),
                    (b"rm /FES/QSHOT.PNG\r", "local@"),
                    (b"sync\r", "synced"),
                    (b"echo LOCAL_SHELL_OK\r", "LOCAL_SHELL_OK"),
                    (b"exit\r", "FES_LOCAL_SHELL_EXIT"),
                ):
                    offset = len(guest.text)
                    guest.serial.sendall(cmd)
                    guest.wait(lambda text, off=offset, m=marker: m in text[off:], args.timeout, f"local shell {marker}")
                record["local_shell"] = {"trigger": "ctrl-]", "uart_check": "passed"}
            guest.press("right")
            record["input_events"] = [{"source": args.input, "key": "right"}]
            guest.wait(lambda text: any(f["seq"] > first["seq"] and f["label"] != first["label"]
                                        for f in frames(text)), args.timeout, "keyboard right navigation")
            screenshots.append(guest.screenshot("right"))
            count = guest.text.count("FES_PREFERENCES_SAVED")
            guest.press(nudge_key)
            record["input_events"].append({"source": args.input, "key": nudge_key})
            guest.wait(lambda text: any(f["safe"] == expected for f in frames(text)) and
                       text.count("FES_PREFERENCES_SAVED") > count,
                       args.timeout, "changed safe area and saved preferences")
            screenshots.append(guest.screenshot("safe-area"))
        record["first_boot_frames"] = frames(guest.text)
    if not args.interactive:
        pcap_bytes = (output / "boot-1" / "network.pcap").read_bytes()
        if b"_fogcast" not in pcap_bytes or agent_target_id.encode() not in pcap_bytes:
            raise RuntimeError("tenfoot network.pcap missing _fogcast mDNS announcement for target_id")
        record["agent_mdns"] = {
            "service": "_fogcast._tcp",
            "target_id": agent_target_id,
            "pcap_verified": True,
        }
    boot_finished = datetime.now(timezone.utc)
    saved, saved_mtime = ctx.preferences("preferences-after-first-boot")
    record["saved_preferences"] = saved
    record["preferences_timestamps"]["after_first_boot_utc"] = saved_mtime.isoformat()
    record["disk"]["after_first_boot_sha256"] = ctx.sha(disk)
    if not args.interactive:
        if round(float(saved.get("safe_area_pct", -1)) * 1000) != expected:
            raise RuntimeError("FAT32 preference file does not contain the changed safe area")
        # FAT32 timestamps have 2-second granularity; require the guest write
        # to land within the live boot window (and advance past the 1980 seed
        # on fresh disks) so reused post-2020 disks cannot mask a stale mtime.
        min_expected = boot_started - timedelta(seconds=4)
        max_expected = boot_finished + timedelta(seconds=10)
        if saved_mtime.year < 2020 or saved_mtime < min_expected or saved_mtime > max_expected:
            raise RuntimeError(
                f"FAT32 preference timestamp {saved_mtime.isoformat()} is outside live boot window "
                f"[{min_expected.isoformat()}, {max_expected.isoformat()}]"
            )
        if record["disk"]["created"] and saved_mtime <= initial_mtime:
            raise RuntimeError(f"FAT32 preference timestamp did not advance past {initial_mtime.isoformat()}")
        if len({s["sha256"] for s in screenshots}) != 3:
            raise RuntimeError("QMP screenshots did not change with navigation and safe area")
        extracted_ota = output / "extracted-ota-image.bin"
        ctx.checked("read-ota-image", ["mcopy", "-o", "-i", disk, f"::FES/OTA/SLOT{target_slot}/IMAGE.BIN", extracted_ota])
        if ctx.sha(extracted_ota) != ota_sha:
            raise RuntimeError(f"staged slot {target_slot} IMAGE.BIN digest mismatch after boot-1")
        extracted_pkg = output / "extracted-core-package.fcore"
        ctx.checked("read-core-package", ["mcopy", "-o", "-i", disk, f"::FES/COREPKGS/{target_pkg_id}.fcore", extracted_pkg])
        if ctx.sha(extracted_pkg) != target_pkg_sha:
            raise RuntimeError(f"persisted core package {target_pkg_id}.fcore digest mismatch after boot-1")
        boot2_port = ctx.free_tcp_port()
        with Guest(ctx.qemu, ctx.elf, output / "boot-2", ctx.command_record, disk=disk, display=ctx.display,
                   usb=args.input == "usb", hostfwd=f"tcp:127.0.0.1:{boot2_port}-:8080") as guest:
            ctx.ready(guest, expected)
            if "FES_PACKAGES_READY " not in guest.text:
                raise RuntimeError("boot-2 missing FES_PACKAGES_READY startup marker")
            with urlopen(Request(f"http://127.0.0.1:{boot2_port}/v1/core-packages",
                                 headers={"Authorization": "Bearer " + agent_token}), timeout=args.timeout) as resp:
                boot2_pkgs = json.load(resp)
            boot2_pkg_ids = {p["package_id"] for p in boot2_pkgs.get("packages", [])}
            if not {pkg_a_id, pkg_b_id}.issubset(boot2_pkg_ids):
                raise RuntimeError(f"boot-2 did not retain uploaded core packages: {boot2_pkgs}")
            with urlopen(Request(f"http://127.0.0.1:{boot2_port}/v1/core-selections",
                                 headers={"Authorization": "Bearer " + agent_token}), timeout=args.timeout) as resp:
                boot2_sels = json.load(resp)
            if {"core_id": "fes.pong", "package_id": target_pkg_id} not in boot2_sels:
                raise RuntimeError(f"boot-2 did not retain selected core package {target_pkg_id}: {boot2_sels}")
            record["agent_packages_boot2"] = {
                "archive_sha256": target_pkg_sha,
                "packages_count": len(boot2_pkg_ids),
                "selections": boot2_sels,
            }
            if f"FES_OTA_READY active_slot={initial_slot} phase=pending " not in guest.text:
                raise RuntimeError(f"boot-2 did not retain pending OTA state on {initial_slot}")
            reboot_health = read_agent("/v1/health", boot2_port)
            if (reboot_health.get("target_id") != agent_target_id or not reboot_health.get("boot_id") or
                    reboot_health["boot_id"] == record["agent_http"]["health"]["boot_id"]):
                raise RuntimeError("guest agent identity did not distinguish the fresh boot of this target")
            record["agent_http"]["reboot_health"] = reboot_health
            ota_pending = read_agent("/v1/ota", boot2_port)
            slot_key = "slot_b" if target_slot == "B" else "slot_a"
            slot_rec = ota_pending.get(slot_key) or {}
            if (ota_pending.get("active_slot") != initial_slot or
                    ota_pending.get("pending_slot") != target_slot or
                    ota_pending.get("phase") != "pending" or
                    ota_pending.get("tries_remaining") != 3 or
                    slot_rec.get("healthy") is not False or
                    slot_rec.get("version") != "2.0.0-qemu"):
                raise RuntimeError(f"unexpected guest /v1/ota pending state across reboot: {ota_pending}")
            cancel_req = Request(f"http://127.0.0.1:{boot2_port}/v1/ota/cancel", data=b"", method="POST",
                                 headers={"Authorization": "Bearer " + agent_token})
            with urlopen(cancel_req, timeout=args.timeout) as resp:
                ota_canceled = json.load(resp)
            if ota_canceled.get("phase") != "idle" or ota_canceled.get("active_slot") != initial_slot:
                raise RuntimeError(f"unexpected guest /v1/ota/cancel state: {ota_canceled}")
            record["agent_ota_boot2"] = {
                "image_sha256": ota_sha,
                "pending": ota_pending,
                "canceled": ota_canceled,
            }
            screenshots.append(guest.screenshot("restored"))
            record["second_boot_frames"] = frames(guest.text)
        reboot_prefs, reboot_mtime = ctx.preferences("preferences-after-reboot")
        record["reboot_preferences"] = reboot_prefs
        record["preferences_timestamps"]["after_reboot_utc"] = reboot_mtime.isoformat()
        if round(float(record["reboot_preferences"].get("safe_area_pct", -1)) * 1000) != expected:
            raise RuntimeError("saved safe area was not retained across reboot")
        record["persistence"] = "verified FAT32 write, PL031 wall-clock timestamp, fresh QEMU boot, loaded preference and displayed safe area"
    record["disk"]["final_sha256"] = ctx.sha(disk)
    record["termination"] = "runner quit its QEMU process(es) through QMP; not guest shutdown evidence"


PROGRAM_RUNNERS = {
    "probe": run_simple_program,
    "mapcheck": run_simple_program,
    "smp": run_simple_program,
    "fabric": run_simple_program,
    "storage": run_simple_program,
    "display": run_display_program,
    "programfetch": run_programfetch_program,
    "network": run_network_program,
    "keyboard": run_keyboard_program,
    "play": run_play_program,
    "packages": run_packages_or_admission_program,
    "admission": run_packages_or_admission_program,
    "tenfoot": run_tenfoot_program,
}
