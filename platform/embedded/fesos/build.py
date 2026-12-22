#!/usr/bin/env python3
"""Build an explicit board image without executing it or opening devices."""
import argparse
import hashlib
import base64
import importlib.util
import ipaddress
import re
import shutil
import json
import os
from pathlib import Path
import sys
import struct
import subprocess

APP = Path(__file__).resolve().parent
ROOT = APP.parents[2]

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from experiment import require_experiment
from nano import c64_scope, launcher_ethernet


def validate_native_elf(data, start, size, link_address):
    """Reject a malformed or out-of-contract static image before publication."""
    if (len(data) < 64 or data[:7] != b"\x7fELF\x02\x01\x01" or
            struct.unpack_from("<HHI", data, 16) != (2, 183, 1)):
        raise ValueError("expected static little-endian AArch64 ELF")
    elf_entry, phoff = struct.unpack_from("<QQ", data, 24)
    ehsize, phsize, count = struct.unpack_from("<HHH", data, 52)
    if (ehsize != 64 or phsize != 56 or not 1 <= count <= 64 or
            phoff > len(data) or count > (len(data) - phoff) // phsize or
            elf_entry % 4 or elf_entry < link_address or elf_entry >= start + size - 0x20000):
        raise ValueError("invalid ELF header or entry")
    segments = []
    executable_entry = False
    for i in range(count):
        typ, flags, offset, va, pa, filesz, memsz, align = struct.unpack_from("<IIQQQQQQ", data, phoff + i * phsize)
        if typ in (2, 3):
            raise ValueError("dynamic ELF or interpreter is unsupported")
        if typ != 1:
            continue
        if (flags & ~7 or pa != va or va < start + 0x10000 or va >= start + size - 0x20000 or
                not memsz or memsz > start + size - 0x20000 - va or filesz > memsz or
                offset > len(data) or filesz > len(data) - offset or
                (align > 1 and (align & (align - 1) or (va - offset) & (align - 1))) or
                any(va < end and begin < va + memsz for begin, end in segments)):
            raise ValueError("ELF segment overlaps a reservation or falls outside owned RAM")
        segments.append((va, va + memsz))
        if flags & 1 and va <= elf_entry < va + filesz:
            executable_entry = True
    if not segments or not executable_entry:
        raise ValueError("ELF entry is not in file-backed executable memory")


def profile_constants(profile):
    """Validate firmware memory and platform readiness, not a board default."""
    expected = {"schema", "firmware", "ram_start", "ram_size", "entry", "reserved", "sd_input_clock_hz", "usb_phy_clock_hz", "uart_index", "network", "display", "fpga_probe", "sd_control", "handoff"}
    optional = {"hdmi_i2c"}
    if not isinstance(profile, dict) or not (expected <= set(profile) <= expected | optional) or type(profile["schema"]) is not int or profile["schema"] != 8:
        raise ValueError("expected exact schema-8 handoff fields")
    if not isinstance(profile["firmware"], str) or not profile["firmware"].strip():
        raise ValueError("firmware identity is required")
    required = {"el1", "single_cpu", "counter_access", "exclusive_devices", "uart_configured", "mmu_off_caches_clean"}
    optional_ready = ("sd_platform_ready", "usb_platform_ready", "ethernet_platform_ready", "display_platform_ready")
    required.update(optional_ready)
    handoff = profile["handoff"]
    if (not isinstance(handoff, dict) or set(handoff) != required or
            any(v is not True for k, v in handoff.items() if k not in optional_ready) or
            any(type(handoff[k]) is not bool for k in optional_ready)):
        raise ValueError("firmware readiness must be explicit; SD, USB, Ethernet and display may be disabled")
    def number(key):
        value = profile[key]
        if type(value) is not int:
            raise ValueError(key + " must be an integer")
        return value
    start, size, entry = (number(k) for k in ("ram_start", "ram_size", "entry"))
    # Board has 1 GiB HPS DDR. TamaGo uses 2 MiB memory block boundaries.
    if start < 0x80000000 or size < 64 << 20 or start + size > 0xc0000000 or start % (2 << 20) or size % (2 << 20):
        raise ValueError("RAM must be an aligned region inside the 1 GiB HPS DDR window")
    if entry != start + 0x20000:
        raise ValueError("link address must leave the first 64 KiB, including the ELF header page, for runtime tables/vectors")
    reserved = profile["reserved"]
    if not isinstance(reserved, list) or not reserved:
        raise ValueError("firmware reservations must be recorded")
    for r in reserved:
        if not isinstance(r, dict) or set(r) != {"start", "size", "owner"} or not isinstance(r["owner"], str) or not r["owner"].strip():
            raise ValueError("invalid reservation")
        a, n = r["start"], r["size"]
        if type(a) is not int or type(n) is not int or a < 0 or n <= 0 or a + n > 1 << 40:
            raise ValueError("invalid reservation bounds")
        if a < start + size and start < a + n:
            raise ValueError("Go RAM overlaps firmware reservation")
    frequency = number("sd_input_clock_hz")
    control = profile["sd_control"]
    # The CPU enters with SD contained. A clock value is not a runtime grant.
    if handoff["sd_platform_ready"] is not False:
        raise ValueError("SD must enter contained; runtime firmware ownership is required")
    if control is None:
        if frequency != 0:
            raise ValueError("disabled SD requires clock 0 and no control service")
    else:
        keys = {"service", "exclusive", "closed_bridges", "synchronous_bounded_return"}
        if (not isinstance(control, dict) or set(control) != keys or
                control["service"] not in ("fes-owned-sd-pio-v1", "fes-owned-sd-dma-v1") or
                any(control[k] is not True for k in keys - {"service"}) or frequency != 200000000):
            raise ValueError("SD requires the explicit owned PIO/DMA service and qualified 200 MHz input")
        if (profile["usb_phy_clock_hz"] != 0 or profile["network"] is not None or
                profile["display"] is not None or profile["fpga_probe"] is not None or
                profile.get("hdmi_i2c") is not None or
                any(handoff[k] for k in ("usb_platform_ready", "ethernet_platform_ready", "display_platform_ready"))):
            raise ValueError("initial closed-bridge SD ownership excludes other active device profiles")
    usb_frequency = number("usb_phy_clock_hz")
    uart_index = number("uart_index")
    if uart_index not in (0, 1):
        raise ValueError("UART index must explicitly select 0 or 1")
    if (profile["handoff"]["usb_platform_ready"] and usb_frequency != 60000000) or (not profile["handoff"]["usb_platform_ready"] and usb_frequency != 0):
        raise ValueError("USB requires 60 MHz ULPI or explicit disabled clock 0")
    # Device discovery never chooses a board MAC, PHY address or DMA window.
    network = profile["network"]
    if profile["handoff"]["ethernet_platform_ready"] != (network is not None):
        raise ValueError("Ethernet readiness must match the explicit network profile")
    if network is not None:
        expected_net = {"mac_index", "phy_address", "phy_id", "mac_address", "csr_clock_hz", "rx_buffer_shift", "address", "gateway", "dma_start", "dma_size", "dma_identity", "rgmii_125mhz_ready"}
        if not isinstance(network, dict) or set(network) != expected_net:
            raise ValueError("invalid network profile fields")
        for key in ("mac_index", "phy_address", "phy_id", "csr_clock_hz", "rx_buffer_shift", "dma_start", "dma_size"):
            if type(network[key]) is not int:
                raise ValueError("network " + key + " must be an integer")
        if not 0 <= network["mac_index"] <= 2 or not 0 <= network["phy_address"] <= 31 or not 0 < network["phy_id"] < 0xffffffff:
            raise ValueError("invalid MAC/PHY identity")
        if not 100000000 <= network["csr_clock_hz"] < 150000000 or network["rx_buffer_shift"] not in (1, 4):
            raise ValueError("unsupported MAC CSR clock/RX register layout")
        mac = network["mac_address"]
        if not isinstance(mac, str) or not re.fullmatch(r"(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}", mac) or int(mac[:2], 16) & 1 or int(mac.replace(":", ""), 16) == 0:
            raise ValueError("require explicit unicast MAC address")
        try:
            address = ipaddress.IPv4Interface(network["address"])
            gateway = ipaddress.IPv4Address(network["gateway"])
        except (ValueError, TypeError) as error:
            raise ValueError("require static IPv4 host/gateway") from error
        subnet = address.network
        if not 1 <= subnet.prefixlen <= 30 or address.ip.is_unspecified or address.ip.is_multicast or address.ip in (subnet.network_address, subnet.broadcast_address) or gateway not in subnet or gateway in (address.ip, subnet.network_address, subnet.broadcast_address) or gateway.is_multicast:
            raise ValueError("invalid static IPv4 host/gateway")
        base, amount = network["dma_start"], network["dma_size"]
        if base < 0x80000000 or amount != 2 << 20 or base % (2 << 20) or base + amount > 0xc0000000 or base >> 30 != start >> 30 or (base < start + size and start < base + amount):
            raise ValueError("require disjoint 2 MiB HPS DMA window in the Go L1 section")
        for r in reserved:
            if base < r["start"] + r["size"] and r["start"] < base + amount:
                raise ValueError("DMA overlaps firmware reservation")
        if network["dma_identity"] is not True or network["rgmii_125mhz_ready"] is not True:
            raise ValueError("Ethernet requires identity DMA and qualified 125 MHz RGMII firmware setup")
    display = profile["display"]
    if profile["handoff"]["display_platform_ready"] != (display is not None):
        raise ValueError("display readiness must match the explicit display profile")
    if display is not None:
        expected_display = {"base", "size", "width", "height", "stride", "format", "lifetime", "firmware_artifact_sha256"}
        if not isinstance(display, dict) or set(display) != expected_display:
            raise ValueError("invalid display profile fields")
        for key in ("base", "size", "width", "height", "stride"):
            if type(display[key]) is not int:
                raise ValueError("display " + key + " must be an integer")
        if (display["width"], display["height"], display["stride"], display["size"]) != (1280, 720, 5120, 4 << 20) or display["format"] != "xrgb8888" or display["lifetime"] != "boot":
            raise ValueError("display requires boot-pinned 720p XRGB8888 in a 4 MiB window")
        artifact = display["firmware_artifact_sha256"]
        if not isinstance(artifact, str) or not re.fullmatch("[0-9a-f]{64}", artifact) or artifact == "0" * 64:
            raise ValueError("display firmware artifact identity is required")
        base, amount = display["base"], display["size"]
        if base < 0x80000000 or base % (2 << 20) or base + amount > 0xc0000000 or base >> 30 != start >> 30 or (base < start + size and start < base + amount):
            raise ValueError("display window must be disjoint HPS DDR in the Go L1 section")
        for r in reserved:
            if base < r["start"] + r["size"] and r["start"] < base + amount:
                raise ValueError("display overlaps firmware reservation")
        if network is not None and base < network["dma_start"] + network["dma_size"] and network["dma_start"] < base + amount:
            raise ValueError("display overlaps Ethernet DMA")
    fpga = profile["fpga_probe"]
    if fpga is not None:
        fields = {"base", "size", "service", "exclusive", "synchronous_bounded_return"}
        if not isinstance(fpga, dict) or set(fpga) != fields:
            raise ValueError("invalid FPGA probe profile fields")
        if fpga["service"] != "intel-sip-mbox-v1-read-only" or fpga["exclusive"] is not True or fpga["synchronous_bounded_return"] is not True:
            raise ValueError("FPGA probe requires exclusive synchronous bounded-return TF-A mailbox v1 service")
        base, amount = fpga["base"], fpga["size"]
        if type(base) is not int or type(amount) is not int or base < 0x82000000 or amount != 2 << 20 or base % (2 << 20) or base + amount > 0xc0000000 or base >> 30 != start >> 30 or (base < start + size and start < base + amount):
            raise ValueError("FPGA probe requires disjoint reserved 2 MiB DDR above BL31")
        for r in reserved:
            if base < r["start"] + r["size"] and r["start"] < base + amount:
                raise ValueError("FPGA probe overlaps firmware reservation")
        if network is not None and base < network["dma_start"] + network["dma_size"] and network["dma_start"] < base + amount:
            raise ValueError("FPGA probe overlaps Ethernet DMA")
        if display is not None and base < display["base"] + display["size"] and display["base"] < base + amount:
            raise ValueError("FPGA probe overlaps display window")
    hdmi_i2c = profile.get("hdmi_i2c")
    if hdmi_i2c is not None:
        hdmi_fields = {"owner", "bus", "fpga_i2c_excluded"}
        if (not isinstance(hdmi_i2c, dict) or set(hdmi_i2c) != hdmi_fields or
                hdmi_i2c["owner"] != "hps-i2c" or type(hdmi_i2c["bus"]) is not int or
                not 0 <= hdmi_i2c["bus"] <= 4 or hdmi_i2c["fpga_i2c_excluded"] is not True):
            raise ValueError("invalid hdmi_i2c profile fields")
    return start, size, entry, frequency, usb_frequency, network, display, fpga, uart_index


def package_option(program, package_id, profile):
    if program == "sdpackages":
        if (not isinstance(package_id,str) or not re.fullmatch('[0-9a-f]{64}',package_id) or
                profile['sd_control'] is None):
            raise ValueError('sdpackages requires an expected package ID and controlled SD profile')
        return package_id
    if package_id is not None:
        raise ValueError('--package-id requires the sdpackages diagnostic')
    return None


def sd_write_option(program, path, profile):
    if program == 'sdfile':
        return sd_file_option(path, profile)
    if program != 'sdwrite':
        if path is not None: raise ValueError('--sd-write-plan requires sdwrite')
        return None
    if (path is None or profile['sd_control'] is None or
            any(profile[k] is not None for k in ('network', 'display', 'fpga_probe')) or
            profile['usb_phy_clock_hz'] != 0):
        raise ValueError('sdwrite requires an explicit card plan and closed SD-only profile')
    raw = path.read_bytes()
    if not 0 < len(raw) <= 4096: raise ValueError('invalid SD write plan length')
    p = json.loads(raw)
    if (not isinstance(p, dict) or set(p) != {'format', 'scope', 'cid', 'sectors', 'mbr_sha256', 'original_sha256'} or
            type(p['format']) is not int or p['format'] != 1 or p['scope'] != 'nano-sd-scratch-write-v1' or
            not isinstance(p['cid'], str) or not re.fullmatch('[0-9a-f]{30}', p['cid']) or p['cid'] in ('0'*30, 'f'*30) or
            type(p['sectors']) is not int or not 4096 <= p['sectors'] <= 1<<32 or p['sectors'] % 1024 or
            any(not isinstance(p[k], str) or not re.fullmatch('[0-9a-f]{64}', p[k]) for k in ('mbr_sha256', 'original_sha256'))):
        raise ValueError('invalid SD scratch plan fields')
    pattern = bytes((i*37 + (i//512)*17 + 0x5a) & 255 for i in range(4096))
    if p['original_sha256'] == hashlib.sha256(pattern).hexdigest():
        raise ValueError('scratch plan would replay an already written pattern')
    return p


def watchdog_option(program, selected, tenfoot, timeout_sec, clock_hz):
    if timeout_sec is None:
        timeout_sec = 0
    if clock_hz is None:
        clock_hz = 0
    if type(timeout_sec) is not int or type(clock_hz) is not int:
        raise ValueError('watchdog timeout and clock Hz must be integers')
    if timeout_sec == 0 and clock_hz == 0:
        return 0, 0
    if program != 'fpgaload' or selected is not True or tenfoot is not True:
        raise ValueError('--watchdog-timeout/--watchdog-clock-hz require Nano fpgaload with --selected-programs and --tenfoot-serial')
    if timeout_sec == 0 or clock_hz == 0:
        raise ValueError('both --watchdog-timeout and --watchdog-clock-hz are required together')
    if not 1 <= timeout_sec <= 60:
        raise ValueError('--watchdog-timeout must be integer seconds in [1, 60]')
    if not 1_000_000 <= clock_hz <= 400_000_000:
        raise ValueError('--watchdog-clock-hz must be Hz in [1000000, 400000000]')
    if timeout_sec * clock_hz > (1 << 31):
        raise ValueError(f'--watchdog-timeout {timeout_sec}s at {clock_hz} Hz exceeds DesignWare WDT 2^31-cycle maximum')
    return timeout_sec, clock_hz


def hdmi_profile_constants(profile):
    """Return generated profile.go constants encoding firmware hdmi_i2c routing."""
    hdmi_i2c = profile.get("hdmi_i2c") if isinstance(profile, dict) else None
    if (isinstance(hdmi_i2c, dict) and
            set(hdmi_i2c) == {"owner", "bus", "fpga_i2c_excluded"} and
            hdmi_i2c.get("owner") == "hps-i2c" and
            type(hdmi_i2c.get("bus")) is int and
            0 <= hdmi_i2c["bus"] <= 4 and
            hdmi_i2c.get("fpga_i2c_excluded") is True):
        return {
            "profileHDMII2CEnabled": True,
            "profileHDMII2COwner": "hps-i2c",
            "profileHDMII2CBus": hdmi_i2c["bus"],
            "profileHDMII2CFPGAExcluded": True,
        }
    return {
        "profileHDMII2CEnabled": False,
        "profileHDMII2COwner": "",
        "profileHDMII2CBus": -1,
        "profileHDMII2CFPGAExcluded": False,
    }


def hdmi_option(program, profile, selected, tenfoot, bus, clock_hz=0, addr='', audio=False):
    """Validate opt-in DE25-Nano HDMI TX / HPS I2C flags; dormant on shipped fpgaload SD profiles.

    Requires the firmware/profile metadata to explicitly declare an `hdmi_i2c`
    capability binding the selected bus (`owner: "hps-i2c"`, matching `bus`,
    and `fpga_i2c_excluded: True`) so an unrouted controller cannot probe pins
    still driven by the FPGA HDMI_I2C_SCL/HDMI_I2C_SDA initializer.

    `fpgaload` builds only from the byte-exact shipped `nano/sd-profile.json` or
    `nano/sd-dma-profile.json` (both omit `hdmi_i2c`), and `profile_constants`
    excludes `hdmi_i2c` alongside closed-bridge `sd_control` (matching
    `network_runtime_options`), so every `fpgaload --hdmi-*` opt-in is
    intentionally dormant and refused until a source-derived HPS-I2C routed SD
    profile ships. `display --hdmi-*` requires a display-enabled schema-8
    profile declaring `hdmi_i2c`. `tests/test_fesos_hdmi_build.py` pins this
    dormancy; see `adv7513/README.md`.
    """
    if clock_hz is None:
        clock_hz = 0
    if addr is None:
        addr = ''
    if audio is None:
        audio = False
    if bus is None and not clock_hz and not addr and not audio:
        return None, 0, '', False
    if type(clock_hz) is not int or type(audio) is not bool or not isinstance(addr, str):
        raise ValueError('HDMI options have invalid types')
    if bus is None:
        raise ValueError('--hdmi-bus is required when any --hdmi-* option is set')
    if type(bus) is not int:
        raise ValueError('--hdmi-bus must be an integer in [0, 4]')
    if program != 'display' and (program != 'fpgaload' or selected is not True or tenfoot is not True):
        raise ValueError('--hdmi-bus requires Nano display or fpgaload with --selected-programs and --tenfoot-serial')
    if program == 'display' and (not isinstance(profile, dict) or not isinstance(profile.get('display'), dict)):
        raise ValueError('--hdmi-bus with display requires a display-enabled firmware profile')
    if not 0 <= bus <= 4:
        raise ValueError('--hdmi-bus must be integer index in [0, 4]')
    if clock_hz != 0 and not 2_000_000 <= clock_hz <= 400_000_000:
        raise ValueError('--hdmi-clock-hz must be Hz in [2000000, 400000000]')
    norm_addr = ''
    if addr != '':
        try:
            parsed_addr = int(addr, 0)
        except ValueError as error:
            raise ValueError(f'--hdmi-addr invalid: {addr}') from error
        if parsed_addr not in (0x39, 0x3d):
            raise ValueError('--hdmi-addr must be 0x39 or 0x3d')
        norm_addr = f'0x{parsed_addr:02x}'
    hdmi_profile = profile.get('hdmi_i2c') if isinstance(profile, dict) else None
    if not isinstance(hdmi_profile, dict) or hdmi_profile.get('owner') != 'hps-i2c' or hdmi_profile.get('bus') != bus or hdmi_profile.get('fpga_i2c_excluded') is not True:
        raise ValueError(
            '--hdmi-* opt-in flags are dormant: the firmware profile must declare '
            'hdmi_i2c with owner="hps-i2c", matching bus, and fpga_i2c_excluded=true'
        )
    return bus, clock_hz, norm_addr, audio


def network_runtime_options(
    program,
    profile,
    selected,
    tenfoot,
    dhcp,
    hostname,
    sntp_server,
    sntp_port,
    allow_100m=False,
    recover_link_flap=False,
):
    """Validate addressing and link options for an explicitly selected launcher MAC."""
    if dhcp is None:
        dhcp = False
    if hostname is None:
        hostname = ""
    if sntp_server is None:
        sntp_server = ""
    if sntp_port is None:
        sntp_port = 0
    if allow_100m is None:
        allow_100m = False
    if recover_link_flap is None:
        recover_link_flap = False
    if type(dhcp) is not bool:
        raise ValueError('--network-dhcp must be a boolean')
    if type(allow_100m) is not bool:
        raise ValueError('--network-allow-100m must be a boolean')
    if type(recover_link_flap) is not bool:
        raise ValueError('--network-recover-link-flap must be a boolean')
    if not isinstance(hostname, str) or not isinstance(sntp_server, str):
        raise ValueError('network hostname and SNTP server must be strings')
    if type(sntp_port) is not int:
        raise ValueError('--network-sntp-port must be an integer')
    hostname = hostname.strip()
    sntp_server = sntp_server.strip()
    if not dhcp and not hostname and not sntp_server and sntp_port == 0 and not allow_100m and not recover_link_flap:
        return False, "", "", 0, False, False
    if program != 'fpgaload' or selected is not True or tenfoot is not True:
        raise ValueError('--network-* opt-in flags require Nano fpgaload with --selected-programs and --tenfoot-serial')
    if not isinstance(profile, dict) or profile.get('network') is None:
        raise ValueError('--network-* flags are dormant without an explicit Ethernet selection')
    if hostname:
        if not dhcp:
            raise ValueError('--network-dhcp-hostname requires --network-dhcp')
        if len(hostname) > 255 or any(ord(c) < 0x20 or ord(c) > 0x7e or c.isspace() or c in "'\"\\" for c in hostname):
            raise ValueError('--network-dhcp-hostname must be printable non-whitespace ASCII <= 255 bytes')
    if sntp_port != 0:
        if not sntp_server:
            raise ValueError('--network-sntp-port requires --network-sntp-server')
        if not 1 <= sntp_port <= 65535:
            raise ValueError('--network-sntp-port must be in [1, 65535]')
    if sntp_server:
        try:
            addr = ipaddress.IPv4Address(sntp_server)
        except ipaddress.AddressValueError as exc:
            raise ValueError(f'--network-sntp-server must be an IPv4 address: {exc}') from None
        if addr.is_unspecified or addr.is_multicast:
            raise ValueError(f'--network-sntp-server cannot be unspecified or multicast: {addr}')
        sntp_server = str(addr)
    return dhcp, hostname, sntp_server, sntp_port, allow_100m, recover_link_flap


def _validate_agent_mdns_name(flag, value, max_len):
    if len(value) > max_len or any(ord(c) < 0x21 or ord(c) > 0x7e or c in "'\"\\" for c in value):
        raise ValueError(f'{flag} must be printable non-whitespace ASCII <= {max_len} bytes without quotes or backslashes')


def agent_runtime_options(
    program,
    profile,
    selected,
    tenfoot,
    writable_storage_plan,
    port=0,
    target_id="",
    allow_unauthenticated=False,
    mdns=False,
    instance="",
    host="",
    ota=False,
    packages=False,
):
    """Validate opt-in fpgaload agentapi/mDNS/OTA/package flags; dormant on every shipped profile.

    fpgaload builds only from the byte-exact nano/sd-profile.json (network: null),
    and profile_constants refuses a network block beside sd_control, so every
    opt-in is refused here or by that pin. tests/test_fesos_build_agent.py
    pins this; see agentapi/README.md.
    """
    if port is None:
        port = 0
    if target_id is None:
        target_id = ""
    if allow_unauthenticated is None:
        allow_unauthenticated = False
    if mdns is None:
        mdns = False
    if instance is None:
        instance = ""
    if host is None:
        host = ""
    if ota is None:
        ota = False
    if packages is None:
        packages = False
    if type(port) is not int:
        raise ValueError('--agent-port must be an integer')
    if any(type(v) is not bool for v in (allow_unauthenticated, mdns, ota, packages)):
        raise ValueError('agentapi boolean options must be booleans')
    if any(not isinstance(v, str) for v in (target_id, instance, host)):
        raise ValueError('agentapi string options must be strings')
    target_id = target_id.strip()
    instance = instance.strip()
    host = host.strip()
    if port == 0 and not target_id and not allow_unauthenticated and not mdns and not instance and not host and not ota and not packages:
        return 0, "", False, False, "", "", False, False
    if program != 'fpgaload' or selected is not True or tenfoot is not True:
        raise ValueError('--agent-* opt-in flags require Nano fpgaload with --selected-programs and --tenfoot-serial')
    if not isinstance(profile, dict) or profile.get('network') is None:
        raise ValueError('--agent-* opt-in flags are dormant: they need a network-enabled firmware profile, '
                         'but fpgaload builds only from nano/sd-profile.json (network: null), whose closed-bridge '
                         'SD ownership excludes Ethernet')
    if not 1 <= port <= 65535:
        raise ValueError('--agent-port must be an integer in [1, 65535]')
    if target_id and not re.fullmatch(r'[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}', target_id):
        raise ValueError('--agent-target-id must be a lowercase UUID')
    if mdns and not target_id:
        raise ValueError('--agent-mdns requires --agent-target-id')
    if (instance or host) and not mdns:
        raise ValueError('--agent-instance and --agent-host require --agent-mdns')
    if instance:
        _validate_agent_mdns_name('--agent-instance', instance, 63)
    if host:
        _validate_agent_mdns_name('--agent-host', host, 253)
    if ota and writable_storage_plan is None:
        raise ValueError('--agent-ota requires --writable-storage-plan')
    if packages and writable_storage_plan is None:
        raise ValueError('--agent-packages requires --writable-storage-plan')
    return port, target_id, allow_unauthenticated, mdns, instance, host, ota, packages


def de25_standard_option(program, enabled, menu_program_map, selected, computer_reload, computer_storage_return, tenfoot_serial, spectrum_program):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--de25-standard-cores must be boolean')
    if not enabled:
        return False
    if (program != 'fpgaload' or menu_program_map is None or not selected or
            not computer_reload or not computer_storage_return or not tenfoot_serial or spectrum_program is not None):
        raise ValueError('--de25-standard-cores requires paired-menu fpgaload without Spectrum48')
    return True


def agent_controllable_option(program, enabled, menu_program_map, selected, tenfoot_serial, has_network, allow_unauthenticated):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--agent-controllable must be boolean')
    if not enabled:
        return False
    if (program != 'fpgaload' or menu_program_map is None or not selected or
            not tenfoot_serial or not has_network or allow_unauthenticated):
        raise ValueError('--agent-controllable requires authenticated network-enabled paired-menu Tenfoot')
    return True


def hps_window_option(base_raw, span_raw):
    if base_raw is None:
        base_raw = ''
    if span_raw is None:
        span_raw = ''
    if not isinstance(base_raw, str) or not isinstance(span_raw, str):
        raise ValueError('--hps-window-base and --hps-window-span must be strings')
    base_raw = base_raw.strip()
    span_raw = span_raw.strip()
    if not base_raw and not span_raw:
        return '', ''
    if not base_raw or not span_raw:
        raise ValueError('--hps-window-base and --hps-window-span must both be set')
    try:
        base = int(base_raw, 0)
        span = int(span_raw, 0)
    except ValueError as err:
        raise ValueError('invalid --hps-window-base or --hps-window-span integer') from err
    if base <= 0 or span <= 0 or span > 0x20000000 or base + span >= (1 << 64):
        raise ValueError('invalid --hps-window-base or --hps-window-span range')
    return base_raw, span_raw


def writable_storage_option(program,path,profile,selected,tenfoot):
    if path is None:return None
    if program!='fpgaload' or selected is not True or tenfoot is not True or profile['sd_control'] is None:
        raise ValueError('writable storage requires selected native Tenfoot and owned SD')
    raw=path.read_bytes()
    if not 0<len(raw)<=4096:raise ValueError('invalid writable storage plan length')
    def unique(pairs):
        out={}
        for key,value in pairs:
            if key in out:raise ValueError('duplicate writable storage field')
            out[key]=value
        return out
    p=json.loads(raw,object_pairs_hook=unique)
    keys={'format','scope','cid','sectors','mbr_sha256','recovery_bytes','recovery_sha256','fit_bytes','fit_sha256'}
    if (not isinstance(p,dict) or set(p)!=keys or type(p['format']) is not int or p['format']!=1 or p['scope']!='nano-owned-fat-storage-v1' or
            not isinstance(p['cid'],str) or not re.fullmatch('[0-9a-f]{30}',p['cid']) or p['cid'] in ('0'*30,'f'*30) or
            type(p['sectors']) is not int or not 131072<=p['sectors']<=1<<32 or p['sectors']%1024 or
            type(p['recovery_bytes']) is not int or not 0<p['recovery_bytes']<=16384 or
            type(p['fit_bytes']) is not int or not 0<p['fit_bytes']<=8<<20 or
            any(not isinstance(p[k],str) or not re.fullmatch('[0-9a-f]{64}',p[k]) for k in ('mbr_sha256','recovery_sha256','fit_sha256'))):
        raise ValueError('invalid writable storage/card plan')
    return p


def appliance_writable_storage_option(program, enabled, writable_plan, profile, selected, tenfoot):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--appliance-writable-storage must be boolean')
    if not enabled:
        return False
    if writable_plan is not None:
        raise ValueError('--appliance-writable-storage and --writable-storage-plan are mutually exclusive')
    if program != 'fpgaload' or selected is not True or tenfoot is not True or profile.get('sd_control') is None:
        raise ValueError('appliance writable storage requires selected native Tenfoot and owned SD')
    return True


def fesdata3_writable_option(program, enabled, appliance_writable):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--fesdata3-writable must be boolean')
    if not enabled:
        return False
    if program != 'fpgaload' or appliance_writable is not True:
        raise ValueError('--fesdata3-writable requires Nano fpgaload with --appliance-writable-storage')
    return True


def panic_reboot_option(program, enabled, selected, tenfoot):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--panic-reboot must be boolean')
    if not enabled:
        return False
    if program != 'fpgaload' or selected is not True or tenfoot is not True:
        raise ValueError('--panic-reboot requires Nano fpgaload with --selected-programs and --tenfoot-serial')
    return True


def display_modes_option(enabled, tenfoot_serial, hdmi_bus):
    """Validate the experimental 50 Hz output setting in Tenfoot."""
    if type(enabled) is not bool or enabled and not tenfoot_serial:
        raise ValueError('--display-modes requires --tenfoot-serial')
    # The --hdmi-bus driver fixes the ADV7513 to VIC 4, so a 50 Hz picture
    # would be announced as 60 Hz. The FPGA's own setup leaves the VIC automatic.
    if enabled and hdmi_bus is not None:
        raise ValueError('--display-modes cannot be combined with --hdmi-bus')
    return enabled


def verify_menu_arena_option(program, enabled, tenfoot):
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--verify-menu-arena must be boolean')
    if not enabled:
        return False
    if program != 'fpgaload' or tenfoot is not True:
        raise ValueError('--verify-menu-arena requires Nano fpgaload with --tenfoot-serial')
    return True


def apply_de25_parity_profile(args, profile):
    """Expand --de25-parity-profile into a non-mutating Namespace of DE25 parity defaults."""
    enabled = getattr(args, 'de25_parity_profile', False)
    if enabled is None:
        enabled = False
    if type(enabled) is not bool:
        raise ValueError('--de25-parity-profile must be boolean')
    if not enabled:
        return args, False
    if args.program != 'fpgaload' or getattr(args, 'menu_project', None) is None or profile.get('sd_control') is None:
        raise ValueError('--de25-parity-profile requires Nano fpgaload with --menu-project and owned SD')
    if getattr(args, 'writable_storage_plan', None) is not None:
        raise ValueError('--de25-parity-profile and --writable-storage-plan are mutually exclusive')
    if getattr(args, 'ddr_read', False) or getattr(args, 'menu_present', False):
        raise ValueError('--de25-parity-profile is incompatible with --ddr-read and --menu-present')
    if any(getattr(args, k, None) is not None for k in ('spectrum48_build', 'spectrum48_package', 'spectrum48_rom', 'spectrum48_tape')):
        raise ValueError('--de25-parity-profile is incompatible with Spectrum48 trial flags')
    resolved = argparse.Namespace(**vars(args))
    for field in (
        'selected_programs',
        'tenfoot_serial',
        'computer_control',
        'computer_reload',
        'computer_storage_return',
        'shared_core_shell',
        'de25_standard_cores',
        'appliance_writable_storage',
        'fesdata3_writable',
        'panic_reboot',
        'sd_multi_block',
        'sd_cmd23',
    ):
        setattr(resolved, field, True)
    if getattr(resolved, 'sd_transfer_clock', 0) == 0:
        resolved.sd_transfer_clock = 50000000
    if getattr(resolved, 'sd_bus_width', 1) == 1:
        resolved.sd_bus_width = 4
    control = profile.get('sd_control')
    if (
        not getattr(resolved, 'sd_adma2', False)
        and isinstance(control, dict)
        and control.get('service') == 'fes-owned-sd-pio-v1'
    ):
        resolved.sd_shared = True
        resolved.pr_shell = True
    if getattr(resolved, 'watchdog_timeout', 0) == 0 and getattr(resolved, 'watchdog_clock_hz', 0) == 0:
        # 20s is the largest integer timeout fitting DesignWare WDT's 2^31 cycles at 100 MHz.
        resolved.watchdog_timeout = 20
        resolved.watchdog_clock_hz = 100000000
    if getattr(resolved, 'shared_usb_input', None) is None and getattr(resolved, 'usb_input', None) is None:
        resolved.shared_usb_input = 'boot-keyboard' if getattr(resolved, 'c64_disk_swap', False) else 'multi'
    if getattr(resolved, 'paired_ethernet', False):
        resolved.network_dhcp = True
    elif profile.get('network') is not None:
        resolved.network_dhcp = True
        resolved.network_allow_100m = True
        resolved.network_recover_link_flap = True
    return resolved, True


def sd_transfer_clock_option(program, requested, plan, writable_plan=None):
    if type(requested) is not int or requested not in (0,25000000,50000000):
        raise ValueError('SD transfer clock must be 0, 25 MHz, or 50 MHz')
    if writable_plan is not None and requested not in (25000000,50000000):
        raise ValueError('native installer requires the selected 25 MHz or 50 MHz transport')
    if requested==50000000 and not (program=='fpgaload' and writable_plan is not None):
        raise ValueError('50 MHz SD transfer clock requires Nano fpgaload with a writable storage plan')
    if requested and not (program=='sdfile' and plan is not None or program=='fpgaload' and writable_plan is not None):
        raise ValueError('25 MHz SD requires a separately bound writable Nano selection')
    return requested


def sd_transport_options(program, bus_width, multi_block, cmd23, profile):
    if type(bus_width) is not int or bus_width not in (1,4):
        raise ValueError('SD bus width must be 1 or 4')
    if type(multi_block) is not bool or type(cmd23) is not bool:
        raise ValueError('SD multi-block and CMD23 flags must be boolean')
    if cmd23 and not multi_block:
        raise ValueError('--sd-cmd23 requires --sd-multi-block')
    if bus_width!=1 or multi_block or cmd23:
        if program!='fpgaload' or profile['sd_control'] is None:
            raise ValueError('fast SD transport options require Nano fpgaload with owned SD')
    return bus_width, multi_block, cmd23


SD_DMA_BASE = 0x95a00000
SD_DMA_BYTES = 2 << 20


def sd_adma2_option(program, requested, profile):
    if type(requested) is not bool:
        raise ValueError('--sd-adma2 flag must be boolean')
    if requested:
        control = profile.get('sd_control')
        if program != 'fpgaload' or not isinstance(control, dict) or control.get('service') != 'fes-owned-sd-dma-v1':
            raise ValueError('--sd-adma2 requires Nano fpgaload with a DMA-capable sd_control profile (service=fes-owned-sd-dma-v1)')
    return requested


def sd_shared_option(program, requested, sd_adma2, profile):
    if type(requested) is not bool:
        raise ValueError('--sd-shared flag must be boolean')
    if requested:
        control = profile.get('sd_control')
        if sd_adma2 or program != 'fpgaload' or not isinstance(control, dict) or control.get('service') != 'fes-owned-sd-pio-v1':
            raise ValueError('--sd-shared requires Nano fpgaload with a PIO sd_control profile (mutually exclusive with --sd-adma2)')
    return requested


def device_dma_layout(sd_adma2, start, size, profile, configuration_map=None, cpu_map=None, tape_memory=None, net=None, display=None, fpga=None):
    """Check selected DMA windows against the firmware and compiled launcher maps."""
    launcher_network = net is not None and configuration_map is not None
    if not (sd_adma2 or launcher_network):
        return 0, 0
    exclusions = [
        (start, start + size),
        (0x94000000, 0x94010000),  # BL31 SDM stream tables and queues
        (0x96080000, 0x96080000 + (32 << 20)),
        (0x99000000, 0x9a000000),
    ]
    exclusions.extend((r['start'], r['start'] + r['size']) for r in profile['reserved'])
    if configuration_map is not None:
        exclusions.append((configuration_map['base'], configuration_map['base'] + configuration_map['size']))
    if cpu_map is not None and cpu_map.get('reader_base'):
        exclusions.append((cpu_map['reader_base'], cpu_map['reader_base'] + cpu_map['reader_bytes']))
    if tape_memory is not None:
        exclusions.append((tape_memory['base'], tape_memory['base'] + tape_memory['bytes']))
    if display is not None:
        exclusions.append((display['base'], display['base'] + display['size']))
    if fpga is not None:
        exclusions.append((fpga['base'], fpga['base'] + fpga['size']))
    if net is not None:
        net_start = net['dma_start']
        net_end = net_start + net['dma_size']
        if launcher_network and any(net_start < end and begin < net_end for begin, end in exclusions):
            raise ValueError('Ethernet DMA window overlaps a compiled launcher or firmware reservation')
        exclusions.append((net_start, net_end))

    if not sd_adma2:
        return 0, 0
    base, amount = SD_DMA_BASE, SD_DMA_BYTES
    if (base < 0x80000000 or amount < (256 << 10) or base % (2 << 20) or amount % (2 << 20) or
            base + amount > 0xc0000000 or base >> 30 != start >> 30):
        raise ValueError('SD ADMA2 DMA window must be 2 MiB aligned inside the Go L1 section')
    # The SD ADMA2 profile excludes the entire interval up to configuration DMA.
    exclusions.append((0x94010000, 0x94800000))
    if any(base < end and begin < base + amount for begin, end in exclusions):
        raise ValueError('SD ADMA2 DMA window overlaps Go RAM, firmware, or device arena')
    return base, amount


def sd_file_option(path, profile):
    if (path is None or profile['sd_control'] is None or
            any(profile[k] is not None for k in ('network','display','fpga_probe')) or profile['usb_phy_clock_hz'] != 0):
        raise ValueError('sdfile requires an explicit FAT/card plan and closed SD-only profile')
    raw = path.read_bytes()
    if not 0 < len(raw) <= 4096:
        raise ValueError('invalid FAT file plan length')
    def unique(pairs):
        result = {}
        for key,value in pairs:
            if key in result: raise ValueError('duplicate FAT file plan field')
            result[key] = value
        return result
    p = json.loads(raw,object_pairs_hook=unique)
    keys={'format','scope','cid','sectors','mbr_sha256','path','recovery_bytes','recovery_sha256','fit_bytes','fit_sha256'}
    if (not isinstance(p,dict) or set(p)!=keys or type(p['format']) is not int or p['format']!=1 or
            p['scope']!='nano-sd-fat-file-v1' or not isinstance(p['cid'],str) or
            not re.fullmatch('[0-9a-f]{30}',p['cid']) or p['cid'] in ('0'*30,'f'*30) or
            type(p['sectors']) is not int or not 131072<=p['sectors']<=1<<32 or p['sectors']%1024 or
            not isinstance(p['path'],str) or not re.fullmatch(r'FES/SDP-[0-9a-f]{16}\.JSN',p['path']) or
            type(p['recovery_bytes']) is not int or not 0<p['recovery_bytes']<=16384 or
            type(p['fit_bytes']) is not int or not 0<p['fit_bytes']<=8<<20 or
            any(not isinstance(p[k],str) or not re.fullmatch('[0-9a-f]{64}',p[k]) for k in ('mbr_sha256','recovery_sha256','fit_sha256'))):
        raise ValueError('invalid FAT file/card plan fields')
    return p


def usb_input_option(program, requested):
    if requested is not None and (program != 'usbcheck' or requested not in ('boot-keyboard', 'gamepad')):
        raise ValueError('--usb-input requires Nano usbcheck and a supported input protocol')
    return (requested or 'boot-keyboard') if program == 'usbcheck' else None


def scratch_inspect_option(program, requested, profile):
    if type(requested) is not bool or requested and (program != 'storage' or profile['sd_control'] is None or
            any(profile[k] is not None for k in ('network', 'display', 'fpga_probe')) or profile['usb_phy_clock_hz'] != 0):
        raise ValueError('--sd-scratch-inspect requires the closed SD-only Nano storage diagnostic')
    return requested


def prepare_rom_selection(archive, rom_path, package_id, rom_bytes, host_go, output, *, spectrum48=False, c64=False):
    """Snapshot selected content and derive its receipt through the shared linker."""
    rom_path = Path(rom_path).resolve(strict=True)
    if not rom_path.is_file() or rom_path.stat().st_size != rom_bytes or rom_bytes not in ((36864,) if c64 else (16384,) if spectrum48 else (4096, 8192)):
        raise ValueError('selected firmware ROM must match the sealed resource')
    with rom_path.open('rb') as stream:
        data = stream.read(rom_bytes+1)
    if len(data) != rom_bytes:
        raise ValueError('selected firmware ROM changed while snapshotting')
    (output/'package.fcore').write_bytes(archive)
    (output/'FIRMWARE.BIN').write_bytes(data)
    env = dict(os.environ, GOTOOLCHAIN='local', GOWORK='off', GOENV='off', GOPROXY='off', GOSUMDB='off', GOMAXPROCS='2')
    command = [str(Path(host_go).resolve(strict=True)), 'run', '-mod=readonly', './cmd/nano-rom-selection',
               *(['--c64'] if c64 else ['--spectrum48'] if spectrum48 else []), str(output/'package.fcore'), str(output/'FIRMWARE.BIN'), package_id]
    result = subprocess.run(command, cwd=APP, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=120)
    (output/'rom-linker.log').write_bytes(result.stderr)
    if result.returncode:
        raise ValueError('shared retained ROM linker failed; see rom-linker.log')
    record = json.loads(result.stdout)
    if (set(record) != {'package_id', 'source_id', 'source_size', 'source_sha256', 'rom_receipt_sha256'} or
            record['package_id'] != package_id or record['source_size'] != rom_bytes or
            record['source_sha256'] != hashlib.sha256(data).hexdigest() or
            not isinstance(record['source_id'], str) or not record['source_id'] or
            not isinstance(record['rom_receipt_sha256'], str) or
            not re.fullmatch('[0-9a-f]{64}', record['rom_receipt_sha256']) or record['rom_receipt_sha256'] == '0'*64):
        raise ValueError('shared ROM linker returned a mismatched selection')
    (output/'rom-selection.json').write_text(json.dumps(record, sort_keys=True, indent=2)+'\n')
    return record


def write_program_catalog(encode, directory, entries):
    """Write matching selection and UI records for staged program choices."""
    programs = [choice for _, _, choice in entries]
    ui = [dict(id=core_id, title=title, program=index)
          for index, (core_id, title, _) in enumerate(entries)]
    if not 1 <= len(programs) <= 16 or len({entry['id'] for entry in ui}) != len(ui):
        raise ValueError('bounded, unique program catalogue entries required')
    records = {
        'CORESEL.JSN': encode(dict(format=1, scope='nano-program-selection-v1', programs=programs)),
        'UI.JSON': encode(dict(format=1, scope='nano-tenfoot-catalog-v1', entries=ui)),
    }
    if any(len(raw) > 8192 for raw in records.values()):
        raise ValueError('program catalogue exceeds the native record limit')
    for name, raw in records.items():
        with (directory / name).open('xb') as output:
            output.write(raw)


def stage_shared_catalog(encode, directory, entries):
    """Combine verified SDK assets without aliasing any selected FAT file."""
    files = {}
    for _, _, choice, source in entries:
        paths = [choice['path'], choice['metadata_path']]
        paths.extend(rom['path'] for rom in choice.get('sources', ()))
        if 'tape' in choice:
            paths.append(choice['tape']['path'])
        for path in paths:
            name = path.removeprefix('FES/')
            if not path.startswith('FES/') or not re.fullmatch(r'[A-Z0-9]{1,8}\.[A-Z0-9]{1,3}', name) or name in {
                    'CORESEL.JSN', 'UI.JSON', 'MENU.FCP', 'MENU.JSN', 'MENUSEL.JSN',
                    'UPLOAD.BIN', 'RECOVERY.JSON', 'PREFS.JSON', 'INSTALL.JSN'} or name in files:
                raise ValueError('shared catalogue contains an invalid or aliased file: '+path)
            files[name] = source[name]
    directory.mkdir(parents=True)
    for name, path in files.items():
        shutil.copyfile(path, directory / name)
    write_program_catalog(encode, directory, [entry[:3] for entry in entries])


def stage_c64(shell, proof, archive_path, rom, disk, host_go, stage, context, platform, configuration):
    stage.mkdir()
    archive = shell.read(archive_path, shell.MAX_ARCHIVE)
    if shell.sha(archive) != proof['archive_sha256']:
        raise ValueError('C64 archive changed after verification')
    receipt = prepare_rom_selection(archive, rom, proof['package_id'],
                                    shell.C64_ROM_BYTES, host_go, stage, c64=True)
    record = shell.record_for(proof, context, platform, configuration, receipt, rom_bytes=shell.C64_ROM_BYTES)
    export = stage / 'export' / 'FES'
    export.mkdir(parents=True)
    (export / 'C64.FCP').write_bytes(archive)
    (export / 'C64.ROM').write_bytes((stage / 'FIRMWARE.BIN').read_bytes())
    metadata = shell.encode(record)
    (export / 'C64.JSN').write_bytes(metadata)
    choice = dict(path='FES/C64.FCP', package_id=record['package_id'],
                  metadata_path='FES/C64.JSN', metadata_sha256=shell.sha(metadata),
                  sources=[dict(id=receipt['source_id'], role='firmware', path='FES/C64.ROM',
                                sha256=receipt['source_sha256'])],
                  rom_receipt_sha256=receipt['rom_receipt_sha256'])
    if disk is not None:
        data = shell.read(disk, 174848)
        if len(data) != 174848:
            raise ValueError('C64 requires a standard 174848-byte D64')
        (export / 'C64.D64').write_bytes(data)
        choice['tape'] = dict(path='FES/C64.D64', format='c64-d64', size=len(data), sha256=shell.sha(data))
    entry = ('c64', 'Commodore 64 PAL', choice)
    write_program_catalog(shell.encode, export, [entry])
    return (*entry, {path.name: path for path in export.iterdir()})


def build(args):
    require_experiment()
    if args.interactive or args.disk is not None or args.qemu is not None or args.display is not None:
        raise ValueError("Nano selection cross-builds only; QEMU/disk/interactive/display options are not accepted")
    if args.program in ("play", "mapcheck", "smp"):
        raise ValueError(args.program+" is a QEMU exercise; use the selected Nano program for a board cross-build")
    if args.profile is None:
        raise ValueError("--board de25-nano requires --profile from the firmware handoff")
    usb_input = usb_input_option(args.program, getattr(args, 'usb_input', None))
    raw = args.profile.resolve().read_bytes()
    profile = json.loads(raw)
    arm64_features = getattr(args, 'arm64_features', False)
    if type(arm64_features) is not bool:
        raise ValueError('ARM64 feature discovery selection must be boolean')
    if raw==(APP.parent/'nano/smmu-profile.json').read_bytes() and args.program!='probe':
        raise ValueError('the source-bound SMMU profile permits only the serial probe')
    start, size, entry, frequency, usb_frequency, net, display, fpga, uart_index = profile_constants(profile)
    args, de25_parity_profile = apply_de25_parity_profile(args, profile)
    expected_package_id=package_option(args.program,args.package_id,profile)
    sd_write_plan=sd_write_option(args.program,getattr(args,'sd_write_plan',None),profile)
    writable_storage_plan=writable_storage_option(args.program,getattr(args,'writable_storage_plan',None),profile,getattr(args,'selected_programs',False),getattr(args,'tenfoot_serial',False))
    appliance_writable=appliance_writable_storage_option(args.program,getattr(args,'appliance_writable_storage',False),writable_storage_plan,profile,getattr(args,'selected_programs',False),getattr(args,'tenfoot_serial',False))
    fesdata3_writable=fesdata3_writable_option(args.program,getattr(args,'fesdata3_writable',False),appliance_writable)
    writable_storage_effective=writable_storage_plan or ({'appliance': True} if appliance_writable else None)
    sd_transfer_clock=sd_transfer_clock_option(args.program,getattr(args,'sd_transfer_clock',0),sd_write_plan,writable_storage_effective)
    sd_bus_width,sd_multi_block,sd_cmd23=sd_transport_options(args.program,getattr(args,'sd_bus_width',1),getattr(args,'sd_multi_block',False),getattr(args,'sd_cmd23',False),profile)
    sd_adma2=sd_adma2_option(args.program,getattr(args,'sd_adma2',False),profile)
    sd_shared=sd_shared_option(args.program,getattr(args,'sd_shared',False),sd_adma2,profile)
    writable_storage_encoded=base64.b64encode(json.dumps(writable_storage_plan,sort_keys=True,separators=(',',':')).encode()).decode() if writable_storage_plan else None
    sd_write_encoded=base64.b64encode(json.dumps(sd_write_plan,sort_keys=True,separators=(',',':')).encode()).decode() if sd_write_plan else None
    sd_scratch_inspect=scratch_inspect_option(args.program,getattr(args,'sd_scratch_inspect',False),profile)
    spec=importlib.util.spec_from_file_location('fes_native_hps_context',APP.parent/'nano/hps_context.py')
    hps=importlib.util.module_from_spec(spec);spec.loader.exec_module(hps)
    menu_present=hps.menu_selection(vars(args))
    menu_read_map=None
    context=io_map=cpu_map=control_map=configuration_map=reader_memory_map=ddr_read_map=computer_map=rom_map=None
    firmware_rom=getattr(args,'firmware_rom',None)
    rom_host_go=getattr(args,'rom_host_go',None)
    rom_selection=None
    active_ddr=getattr(args,'ddr_read',False)
    if type(active_ddr) is not bool or active_ddr and args.program!='fpgaload':
        raise ValueError('--ddr-read requires the Nano fpgaload diagnostic')
    computer_control=getattr(args,'computer_control',False)
    if type(computer_control) is not bool or computer_control and (args.program!='fpgaload' or active_ddr):
        raise ValueError('--computer-control requires control-only Nano fpgaload, separately from --ddr-read')
    computer_reload=getattr(args,'computer_reload',False)
    if type(computer_reload) is not bool or computer_reload and not computer_control:
        raise ValueError('--computer-reload requires the explicitly selected computer-control diagnostic')
    computer_storage_return=getattr(args,'computer_storage_return',False)
    if type(computer_storage_return) is not bool or computer_storage_return and not computer_reload:
        raise ValueError('--computer-storage-return requires the selected two-load computer diagnostic')
    selected_programs=getattr(args,'selected_programs',False)
    tenfoot_serial=getattr(args,'tenfoot_serial',False)
    if (type(selected_programs) is not bool or selected_programs and
            (not computer_control or not computer_reload or not computer_storage_return or not tenfoot_serial)):
        raise ValueError('--selected-programs requires computer control, rearming, owned SD returns and --tenfoot-serial')
    if type(tenfoot_serial) is not bool or tenfoot_serial and not selected_programs:
        raise ValueError('--tenfoot-serial requires the selected native program service')
    c64_disk_swap = getattr(args, 'c64_disk_swap', False)
    if c64_disk_swap and not (getattr(args, 'shared_core_shell', False) and getattr(args, 'c64_d64', None) and tenfoot_serial):
        raise ValueError('--c64-disk-swap requires shared-shell serial Tenfoot with an initial C64 D64')
    lifecycle_trace = getattr(args, 'lifecycle_trace', False)
    if lifecycle_trace and not (args.program == 'fpgaload' and tenfoot_serial):
        raise ValueError('--lifecycle-trace requires Nano fpgaload with --tenfoot-serial')
    verify_menu_arena = verify_menu_arena_option(args.program, getattr(args, 'verify_menu_arena', False), tenfoot_serial)
    watchdog_timeout, watchdog_clock_hz = watchdog_option(
        args.program, selected_programs, tenfoot_serial,
        getattr(args, 'watchdog_timeout', 0), getattr(args, 'watchdog_clock_hz', 0),
    )
    panic_reboot = panic_reboot_option(
        args.program, getattr(args, 'panic_reboot', False), selected_programs, tenfoot_serial,
    )
    paired_mac = launcher_ethernet.selection(args, raw, (APP.parent/'nano/sd-profile.json').read_bytes())
    if paired_mac:
        net = launcher_ethernet.board_network()
    hdmi_bus, hdmi_clock_hz, hdmi_addr, hdmi_audio = hdmi_option(
        args.program, profile, selected_programs, tenfoot_serial,
        getattr(args, 'hdmi_bus', None), getattr(args, 'hdmi_clock_hz', 0),
        getattr(args, 'hdmi_addr', ''), getattr(args, 'hdmi_audio', False),
    )
    display_modes = display_modes_option(getattr(args, 'display_modes', False), tenfoot_serial, hdmi_bus)
    network_dhcp, network_dhcp_hostname, network_sntp_server, network_sntp_port, network_allow_100m, network_recover_link_flap = network_runtime_options(
        args.program, dict(profile, network=net), selected_programs, tenfoot_serial,
        getattr(args, 'network_dhcp', False), getattr(args, 'network_dhcp_hostname', ''),
        getattr(args, 'network_sntp_server', ''), getattr(args, 'network_sntp_port', 0),
        getattr(args, 'network_allow_100m', False), getattr(args, 'network_recover_link_flap', False),
    )
    agent_port, agent_target_id, agent_allow_unauthenticated, agent_mdns, agent_instance, agent_host, agent_ota, agent_packages = agent_runtime_options(
        args.program, profile, selected_programs, tenfoot_serial, writable_storage_effective,
        getattr(args, 'agent_port', 0), getattr(args, 'agent_target_id', ''),
        getattr(args, 'agent_allow_unauthenticated', False), getattr(args, 'agent_mdns', False),
        getattr(args, 'agent_instance', ''), getattr(args, 'agent_host', ''),
        getattr(args, 'agent_ota', False), getattr(args, 'agent_packages', False),
    )
    configuration_retained=getattr(args,'retain_configuration',False)
    if type(configuration_retained) is not bool or (configuration_retained and not (selected_programs and tenfoot_serial)):
        raise ValueError('--retain-configuration requires selected serial Tenfoot programs')
    shared_input=getattr(args,'shared_usb_input',None)
    usb_shared=shared_input is not None
    if usb_shared:
        if (args.program!='fpgaload' or not tenfoot_serial or not selected_programs or
                shared_input not in ('boot-keyboard','gamepad','multi') or getattr(args,'usb_input',None) is not None):
            raise ValueError('--shared-usb-input requires selected serial Tenfoot and one explicit protocol')
        usb_input=shared_input
    usb_control=args.program=='usbcheck' or usb_shared
    program_platform=program_metadata=None
    menu_program_map=None
    menu_assets={}
    menu_project=getattr(args,'menu_project',None)
    if menu_project is not None and (args.program!='fpgaload' or not selected_programs):
        raise ValueError('--menu-project requires selected Nano computer programs')
    package_archive=None
    hps_project=getattr(args,'hps_first_project',None)
    if args.program in ('hpsio','usbcheck','fpgaload'):
        required_profile=('sd-dma-profile.json' if sd_adma2 else 'sd-profile.json') if args.program=='fpgaload' else 'probe-profile.json'
        if hps_project is None or raw!=(APP.parent/'nano'/required_profile).read_bytes():
            raise ValueError('context diagnostics require a sealed HPS-first project and their source-derived serial/SD profile')
        hps_project=hps_project.resolve(strict=True)
        context=hps.derive(hps_project)
        if context['programming_profile'] not in hps.SUPPORTED_PROFILES:
            raise ValueError('unsupported or retired HPS-first programming profile: ' + str(context['programming_profile']))
        if (context['programming_profile']==hps.MENU_PROFILE)!=(menu_present) and args.program=='fpgaload':
            raise ValueError('menu source requires explicit --menu-present and cannot inherit another reader mode')
        rom_profile=hps.uses_held_rom(context)
        if rom_profile and args.program!='usbcheck':
            if not selected_programs or not computer_control or firmware_rom is None or rom_host_go is None:
                raise ValueError('ROM source requires selected computer programs, --firmware-rom and --rom-host-go')
            rom_map=hps.rom(hps_project)
        elif firmware_rom is not None or rom_host_go is not None:
            raise ValueError('firmware ROM selection requires the explicit sealed ROM producer profile')
        if args.program in ('hpsio','usbcheck') or usb_shared:io_map=hps.hps_io(hps_project)
        if args.program=='fpgaload':
            control_map=hps.control(hps_project)
            configuration_map=hps.configuration(hps_project)
            reader_memory_map=hps.reader_memory(hps_project)
            cpu_map=hps.cpu_mapping(control_map,configuration_map,reader_memory_map)
            if active_ddr:ddr_read_map=hps.ddr_read(hps_project)
            if menu_present:menu_read_map=hps.menu_read(hps_project)
            if computer_control:computer_map=hps.computer(hps_project)
            if selected_programs:
                program_platform=hps.program_platform(hps_project)
                if rom_map is None:program_metadata=hps.selected_program(hps_project)
            if menu_project is not None:
                menu_project=menu_project.resolve(strict=True)
                menu_program_map=hps.menu_program(menu_project)
                hps.validate_menu_program(context,program_platform,menu_program_map)
                cpu_map=hps.cpu_mapping(control_map,configuration_map,reader_memory_map,menu_program=menu_program_map)
                menu_assets=hps.menu_assets(menu_project,menu_program_map)
            package_archive=hps.package_archive(hps_project,configuration_map)
            arena_start,arena_end=configuration_map['base'],configuration_map['base']+configuration_map['size']
            exclusions=[(start,start+size),(0x94000000,0x94800000)]+[(r['start'],r['start']+r['size']) for r in profile['reserved']]
            if any(arena_start<end and begin<arena_end for begin,end in exclusions):
                raise ValueError('configuration arena overlaps heap, sealed FIT or firmware')
            if reader_memory_map is not None:
                begin=cpu_map['reader_base'];end=begin+cpu_map['reader_bytes']
                if any(begin<stop and first<end for first,stop in exclusions+[(arena_start,arena_end)]):
                    raise ValueError('reader arena overlaps heap, sealed FIT, configuration or firmware')
    elif hps_project is not None:
        raise ValueError('--hps-first-project requires a native context diagnostic')
    elif firmware_rom is not None or rom_host_go is not None:
        raise ValueError('firmware ROM selection requires a sealed ROM source')
    if args.program == "fpga" and fpga is None:
        raise ValueError("fpga probe requires an explicit read-only service profile")
    tape_memory = hps.initial_tape.staging_layout(cpu_map, profile['reserved'],
        dict(base=0x96080000, bytes=16 << 20)) if args.initial_tape else None
    tape_memory_sha = hps.initial_tape.memory_digest(tape_memory) if tape_memory else None
    sd_dma_base, sd_dma_bytes = device_dma_layout(sd_adma2, start, size, profile, configuration_map, cpu_map, tape_memory, net, display, fpga)
    initial_tape = hps.initial_tape.checked(dict(vars(args), hps_context=context,
        cpu_mapping=cpu_map,
        initial_tape_memory=tape_memory, initial_tape_memory_sha256=tape_memory_sha,
        hps_computer=computer_map, hps_rom=rom_map, hps_configuration=configuration_map,
        usb_control=usb_control, usb_shared=usb_shared, usb_input=usb_input))
    spectrum_paths = [getattr(args, 'spectrum48_'+name, None) for name in ('build', 'package', 'rom')]
    spectrum_tape = getattr(args, 'spectrum48_tape', None)
    shared_shell = getattr(args, 'shared_core_shell', False)
    uart_only = getattr(args, 'tenfoot_uart_only', False)
    if c64_disk_swap and (not usb_shared or usb_input != 'boot-keyboard' or uart_only):
        raise ValueError('--c64-disk-swap requires the shared USB boot keyboard')
    if uart_only and not (usb_shared and shared_shell):
        raise ValueError('--tenfoot-uart-only requires the matched shared-shell USB boot profile')
    if shared_shell and (args.program != 'fpgaload' or not menu_program_map or
                         not all((selected_programs, computer_reload, computer_storage_return, tenfoot_serial))):
        raise ValueError('shared core shell requires paired native Tenfoot')
    spectrum_proof = spectrum_program = None
    if any(spectrum_paths) or spectrum_tape is not None:
        if not all(spectrum_paths) or menu_program_map is None or not tenfoot_serial:
            raise ValueError('Spectrum requires a sealed build, package, ROM and paired Tenfoot')
        producer, spectrum_archive, spectrum_rom = (path.resolve(strict=True) for path in spectrum_paths)
        worker = Path(hps.spectrum48.__file__)
        spectrum_proof = json.loads(subprocess.check_output(
            [sys.executable, str(worker), str(producer), str(spectrum_archive)], timeout=180))
    c64_paths = [getattr(args, 'c64_' + name, None) for name in ('build', 'package', 'rom')]
    c64_disk = getattr(args, 'c64_d64', None)
    c64_proof = None
    zx81_tape = getattr(args, 'zx81_tape', None)
    if zx81_tape is not None and not (shared_shell and initial_tape):
        raise ValueError('--zx81-tape requires the shared shell and initial tape service')
    if any(c64_paths) or c64_disk is not None:
        if not all(c64_paths) or not shared_shell or rom_host_go is None:
            raise ValueError('C64 requires a sealed build, package, ROM and shared-shell Tenfoot')
        producer, c64_archive, c64_rom = (path.resolve(strict=True) for path in c64_paths)
        worker = Path(hps.spectrum48.__file__)
        c64_proof = json.loads(subprocess.check_output(
            [sys.executable, str(worker), '--c64', str(producer), str(c64_archive)], timeout=180))
    if c64_disk_swap and (menu_program_map is None or not c64_proof or not c64_proof.get('c64_picker')):
        raise ValueError('--c64-disk-swap requires paired HDMI Tenfoot and a sealed C64 picker')
    output = args.output.resolve()
    if output.exists() or not output.is_relative_to(ROOT / "out"):
        raise ValueError("output must be a fresh directory beneath this worktree's out/")
    output.mkdir(parents=True)
    if rom_map is not None:
        rom_selection=prepare_rom_selection(package_archive,firmware_rom,context['package_id'],rom_map['bytes'],rom_host_go,output)
        program_metadata=hps.selected_program(hps_project,rom_selection['rom_receipt_sha256'])
        (output/'hps-rom.json').write_bytes(hps.encode(rom_map))
    companion_entries = []
    if spectrum_proof is not None:
        stage = output/'spectrum48'
        stage.mkdir()
        archive = hps.spectrum48.read(spectrum_archive, hps.spectrum48.MAX_ARCHIVE)
        if hps.spectrum48.sha(archive) != spectrum_proof['archive_sha256']:
            raise ValueError('Spectrum archive changed after verification')
        selection = prepare_rom_selection(archive, spectrum_rom, spectrum_proof['package_id'],
                                           hps.spectrum48.ROM_BYTES, rom_host_go, stage, spectrum48=True)
        spectrum_program = hps.spectrum48.record_for(spectrum_proof, context, program_platform,
                                                     configuration_map, selection)
        export = stage/'export'/'FES'
        export.mkdir(parents=True)
        shutil.copyfile(stage/'package.fcore', export/'SPEC48.FCP')
        shutil.copyfile(stage/'FIRMWARE.BIN', export/'SPEC48.ROM')
        metadata = hps.encode(spectrum_program)
        (export/'SPEC48.JSN').write_bytes(metadata)
        choice = dict(path='FES/SPEC48.FCP', package_id=spectrum_program['package_id'],
                      metadata_path='FES/SPEC48.JSN', metadata_sha256=hps.spectrum48.sha(metadata),
                      sources=[dict(id=selection['source_id'], role='firmware', path='FES/SPEC48.ROM',
                                    sha256=selection['source_sha256'])],
                      rom_receipt_sha256=selection['rom_receipt_sha256'])
        if spectrum_tape is not None:
            tape = hps.spectrum48.read(spectrum_tape, 64 << 10)
            (export/'SPEC48.PZX').write_bytes(tape)
            choice['tape'] = dict(path='FES/SPEC48.PZX', format='spectrum-tape',
                                  size=len(tape), sha256=hps.spectrum48.sha(tape))
        spectrum_entry = ('spectrum48', 'ZX Spectrum 48K trial', choice)
        write_program_catalog(hps.encode, export, [spectrum_entry])
        companion_entries.append((*spectrum_entry, {path.name: path for path in export.iterdir()}))
    if c64_proof is not None:
        companion_entries.append(stage_c64(hps.spectrum48, c64_proof, c64_archive, c64_rom, c64_disk,
                                           rom_host_go, output / 'c64', context, program_platform,
                                           configuration_map))
    scope_marker=''
    if getattr(args,'c64_network_scope',False):
        if not paired_mac or not c64_proof:
            raise ValueError('--c64-network-scope requires a fitted C64 in the paired launcher')
        c64_record=json.loads((output/'c64/export/FES/C64.JSN').read_bytes())
        identity=c64_scope.identity_from_proof(c64_proof,c64_record)
        scope_marker=launcher_ethernet.c64_marker(identity)
        paired_mac.update(c64_scope=identity,network_scope='published-menu-and-matched-c64')
    de25_standard_cores = de25_standard_option(
        args.program, getattr(args, 'de25_standard_cores', False),
        menu_program_map, selected_programs, computer_reload, computer_storage_return, tenfoot_serial, spectrum_program,
    )
    pr_shell = getattr(args, 'pr_shell', False)
    if type(pr_shell) is not bool:
        raise ValueError('--pr-shell must be boolean')
    if pr_shell and (args.program != 'fpgaload' or not shared_shell or not de25_standard_cores or not selected_programs or not tenfoot_serial or not sd_shared):
        raise ValueError('--pr-shell requires paired-menu fpgaload with --shared-core-shell, --de25-standard-cores and --sd-shared')
    agent_controllable = agent_controllable_option(
        args.program, getattr(args, 'agent_controllable', False),
        menu_program_map, selected_programs, tenfoot_serial, bool(paired_mac or net), agent_allow_unauthenticated,
    )
    hps_base_raw = getattr(args, 'hps_window_base', '')
    hps_span_raw = getattr(args, 'hps_window_span', '')
    if pr_shell and not hps_base_raw and not hps_span_raw:
        hps_base_raw = '0xa0000000'
        hps_span_raw = '0x10000000'
    hps_window_base, hps_window_span = hps_window_option(hps_base_raw, hps_span_raw)
    if (hps_window_base or hps_window_span) and not de25_standard_cores:
        raise ValueError('--hps-window-base and --hps-window-span require --de25-standard-cores')
    (output / "handoff.json").write_bytes(raw)
    if context is not None:(output/'hps-context.json').write_bytes(hps.encode(context))
    if io_map is not None:(output/'hps-io.json').write_bytes(hps.encode(io_map))
    if cpu_map is not None:(output/'cpu-mapping.json').write_bytes(hps.encode(cpu_map))
    if control_map is not None:(output/'hps-control.json').write_bytes(hps.encode(control_map))
    if configuration_map is not None:(output/'hps-configuration.json').write_bytes(hps.encode(configuration_map))
    if reader_memory_map is not None:(output/'hps-reader-memory.json').write_bytes(hps.encode(reader_memory_map))
    if menu_program_map is not None:(output/'compiled-menu-program.json').write_bytes(hps.encode(menu_program_map))
    for name,raw_asset in menu_assets.items():(output/name).write_bytes(raw_asset)
    if ddr_read_map is not None:(output/'hps-ddr-read.json').write_bytes(hps.encode(ddr_read_map))
    if menu_read_map is not None:(output/'hps-menu-read.json').write_bytes(hps.encode(menu_read_map))
    if computer_map is not None:(output/'hps-computer.json').write_bytes(hps.encode(computer_map))
    if program_platform is not None:
        (output/'program-platform.json').write_bytes(hps.encode(program_platform))
        metadata=hps.encode(program_metadata)
        (output/'PROGRAM.JSN').write_bytes(metadata)
        request={'path':'FES/PKGTEST.BIN','package_id':context['package_id'],
                 'metadata_path':'FES/PROGRAM.JSN','metadata_sha256':hashlib.sha256(metadata).hexdigest()}
        if rom_selection is not None:
            request.update(sources=[{'id':rom_selection['source_id'],'role':'firmware','path':'FES/FIRMWARE.BIN',
                                    'sha256':rom_selection['source_sha256']}],rom_receipt_sha256=rom_selection['rom_receipt_sha256'])
        choices={'format':1,'scope':'nano-program-selection-v1','programs':[request]*(2 if computer_reload else 1)}
        (output/'CORESEL.JSN').write_bytes(hps.encode(choices))
        if shared_shell and (companion_entries or zx81_tape is not None):
            if rom_selection is None:
                raise ValueError('shared catalogue requires the primary held-ROM export')
            primary = dict(request)
            files = {'PKGTEST.BIN': output/'package.fcore', 'PROGRAM.JSN': output/'PROGRAM.JSN',
                     'FIRMWARE.BIN': output/'FIRMWARE.BIN'}
            if zx81_tape is not None:
                # The native DE25 mailbox reserves nine bytes of its 16 KiB tape window.
                tape = hps.spectrum48.read(zx81_tape.resolve(strict=True), 0x3ff7)
                tape_file = output/'GAME.P'
                tape_file.write_bytes(tape)
                files['GAME.P'] = tape_file
                primary['tape'] = dict(path='FES/GAME.P', size=len(tape), sha256=hps.spectrum48.sha(tape))
            stage_shared_catalog(hps.encode, output/'export'/'FES',
                                 [('zx81', 'ZX81 trial', primary, files), *companion_entries])
    uart_base = 0x10c02000 + uart_index * 0x100
    generated = output / "profile.go"
    generated.write_text("//go:build tamago && arm64 && de25nano\n\npackage de25nano\nconst (\n" +
                         f"profileRAMStart = {start}\nprofileRAMSize = {size}\nprofileSDControlEnabled = {str(profile['sd_control'] is not None).lower()}\nprofileSDInputClockHz = {frequency}\nprofileUSBPHYClockHz = {usb_frequency}\nprofileUSBControlEnabled = {str(usb_control).lower()}\nprofileConsoleUARTBase = {uart_base}\n" +
                         f"profileFPGAProbeEnabled = {str(fpga is not None).lower()}\nprofileFPGAProbeBase = {fpga['base'] if fpga else 0}\nprofileFPGAProbeBytes = {fpga['size'] if fpga else 0}\n)\n")
    with generated.open('a') as stream:
        stream.write('const profileInitialTapeEnabled = '+str(initial_tape).lower()+'\n')
        stream.write('const (\nprofileInitialTapeBase = '+str(tape_memory['base'] if tape_memory else 0)+'\nprofileInitialTapeBytes = '+str(tape_memory['bytes'] if tape_memory else 0)+'\n)\n')
        stream.write('const (\nprofileConfigurationBase = '+str(configuration_map['base'] if configuration_map else 0)+'\nprofileConfigurationBytes = '+str(configuration_map['size'] if configuration_map else 0)+'\nprofileConfigurationRetained = '+str(configuration_retained).lower()+'\n)\n')
        stream.write('const (\nprofileFabricControlBase = '+str(control_map['cpu_base'] if control_map else 0)+'\nprofileFabricControlBytes = '+str(control_map['span'] if control_map else 0)+'\n)\n')
        stream.write('const (\nprofileReaderMemoryBase = '+str(cpu_map['reader_base'] if cpu_map else 0)+'\nprofileReaderMemoryArenaBytes = '+str(cpu_map['reader_bytes'] if cpu_map else 0)+'\n)\n')
        stream.write('const (\nprofileSDDMABase = '+str(sd_dma_base)+'\nprofileSDDMABytes = '+str(sd_dma_bytes)+'\n)\n')
    network_constants = {"profileNetworkEnabled": net is not None,
                         "profileNetworkAdapter": paired_mac["adapter"] if paired_mac else "",
                         "profileNetworkInMenuOnly": bool(paired_mac),
                         "profileC64NetworkScope": scope_marker,
                         "profileNetworkMACVersion": paired_mac["mac_version"] if paired_mac else 0,
                         "profileNetworkPoolBytes": paired_mac["dma_bytes"] if paired_mac else (net["dma_size"] if net else 0),
                         "profileNetworkBase": 0x10810000 + (net["mac_index"] * 0x10000) if net else 0,
                         "profileNetworkPHY": net["phy_address"] if net else 0,
                         "profileNetworkPHYID": net["phy_id"] if net else 0,
                         "profileNetworkClock": net["csr_clock_hz"] if net else 0,
                         "profileNetworkRXShift": net["rx_buffer_shift"] if net else 0,
                         "profileNetworkMAC": net["mac_address"] if net else "",
                         "profileNetworkAddress": net["address"] if net else "",
                         "profileNetworkGateway": net["gateway"] if net else "",
                         "profileNetworkDMAStart": net["dma_start"] if net else 0,
                         "profileNetworkDMABytes": net["dma_size"] if net else 0}
    with generated.open("a") as stream:
        stream.write("const (\n" + "".join(key + " = " + json.dumps(value) + "\n" for key, value in network_constants.items()) + ")\n")
    display_constants = {"profileDisplayEnabled": display is not None,
                         "profileDisplayBase": display["base"] if display else 0,
                         "profileDisplayBytes": display["size"] if display else 0,
                         "profileDisplayWidth": display["width"] if display else 0,
                         "profileDisplayHeight": display["height"] if display else 0,
                         "profileDisplayStride": display["stride"] if display else 0,
                         "profileDisplayArtifact": display["firmware_artifact_sha256"] if display else ""}
    with generated.open("a") as stream:
        stream.write("const (\n" + "".join(key + " = " + json.dumps(value) + "\n" for key, value in display_constants.items()) + ")\n")
    hdmi_constants = hdmi_profile_constants(profile)
    with generated.open("a") as stream:
        stream.write("const (\n" + "".join(key + " = " + json.dumps(value) + "\n" for key, value in hdmi_constants.items()) + ")\n")
    serial_generated = output / "serial-profile.go"
    serial_generated.write_text("//go:build tamago && arm64 && de25nano\n\npackage serial\n" +
                                f"const profileConsoleUARTBase = {uart_base}\n")
    overlay = output / "overlay.json"
    replacements={
        str(APP / "board/de25nano/profile.go"): str(generated),
        str(APP / "serial/profile-de25.go"): str(serial_generated),
    }
    if package_archive is not None:
        (output/'package.fcore').write_bytes(package_archive)
    env = dict(os.environ, GOOS="tamago", GOARCH="arm64", CGO_ENABLED="0", GOOSPKG="github.com/usbarmory/tamago",
               GOTOOLCHAIN="local", GOENV="off", GOWORK="off", GOPROXY="off", GOSUMDB="off",
               GOMODCACHE=str(args.module_cache.resolve()), GOCACHE=str(ROOT / "out/embedded-base-tools/tamago/cache"))
    compiler = args.compiler.resolve()
    # IRQ relay may wake a sleeping goroutine after its timer left the heap.
    # Bound the pinned runtime's reverse scan by the backing slice base.
    goroot = Path(subprocess.check_output([str(compiler), "env", "GOROOT"], env=env, text=True).strip())
    timer_source = goroot / "src/runtime/sys_tamago_arm64.s"
    timer_bytes = timer_source.read_bytes()
    if hashlib.sha256(timer_bytes).hexdigest() != "af9b4bd13957be13af569cb72cd31f2ce55c1e3c10d304b49169c2bb3eaccace":
        raise ValueError("review ARM64 timer lookup against the selected TamaGo runtime")
    timer_overlay = output / "sys_tamago_arm64.s"
    timer_overlay.write_bytes(timer_bytes.replace(
        b"ADD\tR2, R0, R0\n\tB\tcheck\nprev:\n\tSUB\t$(timerWhen__size), R0\n\tCMP\t$0, R0\n\tBEQ\tfail",
        b"ADD\tR2, R0, R0\n\tB\tcheck\nprev:\n\tCBZ\tR2, fail\n\tSUB\t$(timerWhen__size), R2\n\tSUB\t$(timerWhen__size), R0"))
    replacements[str(timer_source)] = str(timer_overlay)
    cpu_feature_overlay = None
    feature_sources = {}
    if arm64_features:
        from cpu_features import prepare
        patches, cpu_feature_overlay, feature_inputs = prepare(compiler, output, env)
        replacements.update(patches)
        feature_sources = {p: hashlib.sha256(p.read_bytes()).hexdigest() for p in feature_inputs}
    overlay.write_text(json.dumps({'Replace':replacements}))
    options = ["-mod=readonly", "-tags=" + ("de25nano,de25tenfootserial" if tenfoot_serial else "de25nano"), "-overlay=" + str(overlay)]
    command = [str(compiler), "list", "-deps", "-json", *options, "./cmd/" + args.program]
    deps = subprocess.check_output(command, cwd=APP, env=env, text=True)
    from run import objects, sha
    packages = list(objects(deps))
    forbidden = {"github.com/fes-system/fes/platform/embedded/fesos" + name for name in ("/board/qemuvirt", "/display")}
    if any(p["ImportPath"] in forbidden for p in packages):
        raise ValueError("Nano dependency graph includes a QEMU device backend")
    forbidden_files = {"virtio.go", "xhci_tamago.go", "xhci_tamago.s", "ramfb.go", "nic_tamago.go"}
    if any(forbidden_files.intersection(p.get("GoFiles", []) + p.get("SFiles", [])) for p in packages):
        raise ValueError("Nano selected a QEMU controller implementation")
    files = {APP.parent / "experiment.py", APP / "go.mod", APP / "go.sum", APP / "build.py", APP / "run.py", APP / "run_args.py", APP / "toolchain.lock.toml", APP.parent/'nano/smmu-profile.json'}
    files.add(Path(launcher_ethernet.__file__))
    if scope_marker:files.add(Path(c64_scope.__file__))
    if paired_mac:
        files.add(generated)
    if arm64_features:
        files.update({APP/'cpu_features.py', overlay})
        files.update(p for p in feature_sources if p.is_relative_to(ROOT))
    if context is not None:files.update(hps.inputs())
    if spectrum_program is not None or shared_shell:
        files.add(Path(hps.spectrum48.__file__))
    if rom_map is not None:files.add(APP/'cmd/nano-rom-selection/main.go')
    for p in packages:
        directory = Path(p["Dir"])
        if directory.is_relative_to(ROOT):
            for field in ("GoFiles", "SFiles", "EmbedFiles"):
                files.update(directory / f for f in p.get(field, []))
    sources = {str(p.relative_to(ROOT)): sha(p) for p in sorted(files)}
    elf = output / (args.program + ".elf")
    link_flags=f"-s -w -T {entry:#x} -R 0x1000"
    if usb_control:
        link_flags+=' -X main.expectedUSBControl='+('owned-shared-usb-pio-v1' if usb_shared else 'owned-usb-pio-v1')+' -X main.expectedUSBInput='+usb_input
    if uart_only:link_flags+=' -X main.expectedTenfootUARTOnly=1'
    if expected_package_id:link_flags+=' -X main.expectedPackageID='+expected_package_id
    if sd_write_encoded:link_flags+=' -X main.expectedSDWritePlan='+sd_write_encoded
    if sd_transfer_clock:link_flags+=' -X main.expectedSDTransferClock='+str(sd_transfer_clock)
    if sd_bus_width==4:link_flags+=' -X main.expectedSDBusWidth=4'
    if sd_multi_block:link_flags+=' -X main.expectedSDMultiBlock=1'
    if sd_cmd23:link_flags+=' -X main.expectedSDCMD23=1'
    if sd_adma2:link_flags+=' -X main.expectedSDADMA2=1'
    if sd_shared:link_flags+=' -X main.expectedSDShared=1'
    if writable_storage_encoded:link_flags+=' -X main.expectedWritableStoragePlan='+writable_storage_encoded
    if appliance_writable:link_flags+=' -X main.expectedApplianceWritableStorage=1'
    if fesdata3_writable:link_flags+=' -X main.expectedFESData3Writable=1'
    if panic_reboot:link_flags+=' -X main.expectedPanicReboot=1'
    if sd_scratch_inspect:link_flags+=' -X main.expectedScratchInspect=1'
    if context is not None:link_flags+=' -X main.expectedBootContext='+base64.b64encode(hps.encode(context)).decode()
    if io_map is not None:link_flags+=' -X main.expectedHPSIO='+base64.b64encode(hps.encode(io_map)).decode()
    if control_map is not None:link_flags+=' -X main.expectedControlMap='+base64.b64encode(hps.encode(control_map)).decode()
    if configuration_map is not None:link_flags+=' -X main.expectedConfigurationMap='+base64.b64encode(hps.encode(configuration_map)).decode()
    if reader_memory_map is not None:link_flags+=' -X main.expectedReaderMemoryMap='+base64.b64encode(hps.encode(reader_memory_map)).decode()
    if ddr_read_map is not None:link_flags+=' -X main.expectedDDRReadMap='+base64.b64encode(hps.encode(ddr_read_map)).decode()
    if menu_present:
        link_flags+=' -X main.expectedMenuPresent=1'
        link_flags+=' -X main.expectedMenuReadMap='+base64.b64encode(hps.encode(menu_read_map)).decode()
    if tenfoot_serial:link_flags+=' -X main.expectedTenfootSerial=1'
    if c64_disk_swap:link_flags+=' -X main.expectedC64DiskSwap=1'
    if display_modes:link_flags+=' -X main.expectedDisplayModes=1'
    if lifecycle_trace:link_flags+=' -X main.expectedLifecycleTrace=1'
    if verify_menu_arena:link_flags+=' -X main.expectedVerifyMenuArena=1'
    if watchdog_timeout:
        link_flags += f' -X main.expectedWatchdogTimeout={watchdog_timeout} -X main.expectedWatchdogClockHz={watchdog_clock_hz}'
    if hdmi_bus is not None:
        link_flags += f' -X main.expectedHDMIBus={hdmi_bus}'
        if hdmi_clock_hz:
            link_flags += f' -X main.expectedHDMIClockHz={hdmi_clock_hz}'
        if hdmi_addr:
            link_flags += f' -X main.expectedHDMIAddr={hdmi_addr}'
        if hdmi_audio:
            link_flags += ' -X main.expectedHDMIAudio=1'
    if network_dhcp:
        link_flags += ' -X main.expectedNetworkDHCP=1'
        if network_dhcp_hostname:
            link_flags += f' -X main.expectedNetworkDHCPHostname={network_dhcp_hostname}'
    if network_sntp_server:
        link_flags += f' -X main.expectedNetworkSNTPServer={network_sntp_server}'
        if network_sntp_port:
            link_flags += f' -X main.expectedNetworkSNTPPort={network_sntp_port}'
    if network_allow_100m:
        link_flags += ' -X main.expectedNetworkAllow100M=1'
    if network_recover_link_flap:
        link_flags += ' -X main.expectedNetworkRecoverLinkFlap=1'
    if agent_port:
        link_flags += f' -X main.expectedAgentPort={agent_port}'
        if agent_target_id:
            link_flags += f' -X main.expectedAgentTargetID={agent_target_id}'
        if agent_allow_unauthenticated:
            link_flags += ' -X main.expectedAgentAllowUnauthenticated=1'
        if agent_mdns:
            link_flags += ' -X main.expectedAgentMDNS=1'
        if agent_instance:
            link_flags += f' -X main.expectedAgentInstance={agent_instance}'
        if agent_host:
            link_flags += f' -X main.expectedAgentHost={agent_host}'
        if agent_ota:
            link_flags += ' -X main.expectedAgentOTA=1'
        if agent_packages:
            link_flags += ' -X main.expectedAgentPackages=1'
    if initial_tape:link_flags+=' -X main.expectedInitialTape=1'
    if computer_map is not None:link_flags+=' -X main.expectedComputerMap='+base64.b64encode(hps.encode(computer_map)).decode()
    if context is not None and context['programming_profile']==hps.COMPUTER_PROFILE:link_flags+=' -X main.expectedNativeComputer=1'
    if rom_map is not None:link_flags+=' -X main.expectedROMMap='+base64.b64encode(hps.encode(rom_map)).decode()
    if computer_reload:link_flags+=' -X main.expectedComputerReload=1'
    if computer_storage_return:link_flags+=' -X main.expectedComputerStorageReturn=1'
    if program_platform is not None:
        link_flags+=' -X main.expectedProgramPlatform='+base64.b64encode(hps.encode(program_platform)).decode()
        link_flags+=' -X main.expectedSelectedPrograms=1'
    if menu_program_map is not None:link_flags+=' -X main.expectedCompiledMenuProgram='+base64.b64encode(hps.encode(menu_program_map)).decode()
    if shared_shell:
        link_flags += " -X main.expectedSharedCoreShell=1"
    elif spectrum_program is not None:
        link_flags += ' -X main.expectedCompiledSpectrum48=' + base64.b64encode(hps.encode(spectrum_program)).decode()
    if de25_standard_cores:
        link_flags += " -X main.expectedDE25StandardCores=1"
    if pr_shell:
        link_flags += " -X main.expectedHdmiPrShell=1"
    if agent_controllable:
        link_flags += " -X main.expectedAgentControllable=1"
    if hps_window_base:
        link_flags += f" -X main.expectedHPSWindowBase={hps_window_base} -X main.expectedHPSWindowSpan={hps_window_span}"
    command = [str(compiler), "build", *options, "-trimpath", "-ldflags", link_flags, "-o", str(elf), "./cmd/" + args.program]
    with (output / "build.log").open("w") as log:
        subprocess.run(command, cwd=APP, env=env, stdout=log, stderr=subprocess.STDOUT, check=True)
    data = elf.read_bytes()
    validate_native_elf(data, start, size, entry)
    if context is not None and (hps.derive(hps_project)!=context or base64.b64encode(hps.encode(context)) not in data):
        raise ValueError('HPS source context changed or was not linked into the native image')
    if io_map is not None and (hps.hps_io(hps_project)!=io_map or base64.b64encode(hps.encode(io_map)) not in data):
        raise ValueError('HPS I/O map changed or was not linked into the native image')
    if control_map is not None and (hps.control(hps_project)!=control_map or base64.b64encode(hps.encode(control_map)) not in data):
        raise ValueError('FPGA control map changed or was not linked into the native image')
    if configuration_map is not None and (hps.configuration(hps_project)!=configuration_map or
            base64.b64encode(hps.encode(configuration_map)) not in data or hps.package_archive(hps_project,configuration_map)!=package_archive):
        raise ValueError('sealed configuration map or selected package archive changed')
    if configuration_map is not None and (hps.reader_memory(hps_project)!=reader_memory_map or reader_memory_map is not None and
            base64.b64encode(hps.encode(reader_memory_map)) not in data):
        raise ValueError('sealed reader memory changed or was not linked into the native image')
    if ddr_read_map is not None and (hps.ddr_read(hps_project)!=ddr_read_map or
            base64.b64encode(hps.encode(ddr_read_map)) not in data):
        raise ValueError('sealed DDR read contract changed or was not linked into the native image')
    if menu_read_map is not None and (hps.menu_read(hps_project)!=menu_read_map or
            base64.b64encode(hps.encode(menu_read_map)) not in data):
        raise ValueError('sealed menu access changed or was not linked into the native image')
    if computer_map is not None and (hps.computer(hps_project)!=computer_map or
            base64.b64encode(hps.encode(computer_map)) not in data):
        raise ValueError('sealed computer control changed or was not linked into the native image')
    if rom_map is not None and (hps.rom(hps_project)!=rom_map or base64.b64encode(hps.encode(rom_map)) not in data or
            hashlib.sha256(Path(firmware_rom).read_bytes()).hexdigest()!=rom_selection['source_sha256']):
        raise ValueError('sealed ROM resource or selected firmware content changed during build')
    if program_platform is not None and (hps.program_platform(hps_project)!=program_platform or
            hps.selected_program(hps_project,rom_selection['rom_receipt_sha256'] if rom_selection else None)!=program_metadata or base64.b64encode(hps.encode(program_platform)) not in data):
        raise ValueError('compiled program platform or example selected metadata changed')
    if sources != {str(p.relative_to(ROOT)): sha(p) for p in sorted(files)}:
        raise ValueError("sources changed while building")
    if menu_program_map is not None and (hps.menu_assets(menu_project,menu_program_map)!=menu_assets or
            base64.b64encode(hps.encode(menu_program_map)) not in data):
        raise ValueError('compiled menu companion changed or was not linked into the native image')
    if spectrum_program is not None and not shared_shell and base64.b64encode(hps.encode(spectrum_program)) not in data:
        raise ValueError('Spectrum companion was not linked into the native image')
    if feature_sources != {p: sha(p) for p in feature_sources}:
        raise ValueError('ARM64 feature discovery inputs changed while building')
    if sd_write_plan is not None and (sd_write_option(args.program,args.sd_write_plan,profile)!=sd_write_plan or sd_write_encoded.encode() not in data):
        raise ValueError('SD write plan changed during compilation or was not linked')
    if sd_transfer_clock and str(sd_transfer_clock).encode() not in data:
        raise ValueError('selected SD transfer clock was not linked')
    if sd_bus_width==4 and b'4' not in data:
        raise ValueError('selected SD bus width was not linked')
    if (sd_multi_block or sd_cmd23 or sd_adma2 or sd_shared) and b'1' not in data:
        raise ValueError('selected SD multi-block/CMD23/ADMA2/shared setting was not linked')
    if watchdog_timeout and (str(watchdog_timeout).encode() not in data or str(watchdog_clock_hz).encode() not in data):
        raise ValueError('selected watchdog settings were not linked')
    if hdmi_bus is not None:
        if str(hdmi_bus).encode() not in data:
            raise ValueError('selected HDMI I2C bus was not linked')
        if hdmi_clock_hz and str(hdmi_clock_hz).encode() not in data:
            raise ValueError('selected HDMI I2C clock was not linked')
        if hdmi_addr and hdmi_addr.encode() not in data:
            raise ValueError('selected HDMI I2C address was not linked')
        if hdmi_audio and b'1' not in data:
            raise ValueError('selected HDMI audio setting was not linked')
    if network_dhcp and b'1' not in data:
        raise ValueError('selected network DHCP setting was not linked')
    if network_dhcp_hostname and network_dhcp_hostname.encode() not in data:
        raise ValueError('selected network DHCP hostname was not linked')
    if network_sntp_server and network_sntp_server.encode() not in data:
        raise ValueError('selected network SNTP server was not linked')
    if network_sntp_port and str(network_sntp_port).encode() not in data:
        raise ValueError('selected network SNTP port was not linked')
    if (network_allow_100m or network_recover_link_flap) and b'1' not in data:
        raise ValueError('selected network 100M/link-flap setting was not linked')
    if agent_port:
        if str(agent_port).encode() not in data:
            raise ValueError('selected agentapi port was not linked')
        if agent_target_id and agent_target_id.encode() not in data:
            raise ValueError('selected agentapi target ID was not linked')
        if agent_instance and agent_instance.encode() not in data:
            raise ValueError('selected agentapi mDNS instance was not linked')
        if agent_host and agent_host.encode() not in data:
            raise ValueError('selected agentapi mDNS host was not linked')
        if (agent_allow_unauthenticated or agent_mdns or agent_ota or agent_packages) and b'1' not in data:
            raise ValueError('selected agentapi mDNS/OTA/packages/auth setting was not linked')
    if writable_storage_plan is not None and (writable_storage_option(args.program,args.writable_storage_plan,profile,args.selected_programs,args.tenfoot_serial)!=writable_storage_plan or writable_storage_encoded.encode() not in data):
        raise ValueError('writable storage plan changed or was not linked')
    if appliance_writable and b'1' not in data:
        raise ValueError('appliance writable storage setting was not linked')
    if (fesdata3_writable or panic_reboot) and b'1' not in data:
        raise ValueError('selected FESDATA3 writable storage or panic reboot setting was not linked')
    if verify_menu_arena and b'1' not in data:
        raise ValueError('selected verify-menu-arena setting was not linked')
    if (de25_standard_cores or pr_shell or agent_controllable) and b'1' not in data:
        raise ValueError('selected DE25 parity or controllable agent flag was not linked')
    if hps_window_base and (hps_window_base.encode() not in data or hps_window_span.encode() not in data):
        raise ValueError('selected HPS window base/span was not linked')
    report = {**({"launcher_ethernet": paired_mac} if paired_mac else {}),
              "status": "cross-built", "board": "de25-nano", "program": args.program,
              "sd_write_plan":sd_write_plan,"sd_write_plan_sha256":hashlib.sha256(base64.b64decode(sd_write_encoded)).hexdigest() if sd_write_encoded else None,
              "sd_transfer_clock_hz":sd_transfer_clock,
              "sd_bus_width":sd_bus_width,
              "sd_multi_block":sd_multi_block,
              "sd_cmd23":sd_cmd23,
              "sd_adma2":sd_adma2,"sd_shared":sd_shared,"sd_dma_base":sd_dma_base,"sd_dma_bytes":sd_dma_bytes,
              "lifecycle_trace":lifecycle_trace,
              "verify_menu_arena":verify_menu_arena,
              "watchdog_timeout_seconds":watchdog_timeout,"watchdog_clock_hz":watchdog_clock_hz,
              "hdmi_bus":hdmi_bus,"hdmi_clock_hz":hdmi_clock_hz,"hdmi_addr":hdmi_addr,"hdmi_audio":hdmi_audio,
              "network_dhcp":network_dhcp,"network_dhcp_hostname":network_dhcp_hostname,
              "network_sntp_server":network_sntp_server,"network_sntp_port":network_sntp_port,
              "network_allow_100m":network_allow_100m,"network_recover_link_flap":network_recover_link_flap,
              "agent_port":agent_port,"agent_target_id":agent_target_id,
              "agent_allow_unauthenticated":agent_allow_unauthenticated,"agent_mdns":agent_mdns,
              "agent_instance":agent_instance,"agent_host":agent_host,"agent_ota":agent_ota,
              "agent_packages":agent_packages,
              "writable_storage_plan":writable_storage_plan,
              "appliance_writable_storage":appliance_writable,
              "fesdata3_writable":fesdata3_writable,
              "panic_reboot":panic_reboot,
              **({"de25_parity_profile": True} if de25_parity_profile else {}),
              "sd_scratch_inspect":sd_scratch_inspect,
              "arm64_features":arm64_features,"cpu_feature_overlay":cpu_feature_overlay,
              "configuration_retained":configuration_retained,
              "expected_package_id":expected_package_id,"usb_control":usb_control,"usb_shared":usb_shared,"usb_input":usb_input,
              "hps_context":context,"hps_context_sha256":hps.digest(context) if context else None,
              "hps_io":io_map,"hps_io_sha256":hps.digest(io_map) if io_map else None,
              "cpu_mapping":cpu_map,"cpu_mapping_sha256":hps.digest(cpu_map) if cpu_map else None,
              "hps_control":control_map,"hps_control_sha256":hps.digest(control_map) if control_map else None,
              "hps_configuration":configuration_map,"hps_configuration_sha256":hps.digest(configuration_map) if configuration_map else None,
              "hps_reader_memory":reader_memory_map,"hps_reader_memory_sha256":hps.digest(reader_memory_map) if reader_memory_map else None,
              "hps_ddr_read":ddr_read_map,"hps_ddr_read_sha256":hps.digest(ddr_read_map) if ddr_read_map else None,
              "menu_present":menu_present,"hps_menu_read":menu_read_map,"hps_menu_read_sha256":hps.digest(menu_read_map) if menu_read_map else None,
              "hps_computer":computer_map,"hps_computer_sha256":hps.digest(computer_map) if computer_map else None,
              "hps_rom":rom_map,"hps_rom_sha256":hps.digest(rom_map) if rom_map else None,
              "rom_selection":rom_selection,"rom_host_go_sha256":sha(Path(rom_host_go).resolve()) if rom_map else None,
              "computer_reload":computer_reload,
              "computer_storage_return":computer_storage_return,
              "selected_programs":selected_programs,"tenfoot_serial":tenfoot_serial,"initial_tape":initial_tape,
              "c64_disk_swap":c64_disk_swap,
              "display_modes":display_modes,
              "initial_tape_memory":tape_memory,"initial_tape_memory_sha256":tape_memory_sha,
              **({"spectrum48_program": spectrum_program, "spectrum48_program_sha256": hps.digest(spectrum_program)}
                 if spectrum_program is not None and not shared_shell else {}),
              **({"shared_core_shell": True} if shared_shell else {}),
              **({"de25_standard_cores": True} if de25_standard_cores else {}),
              **({"pr_shell": True} if pr_shell else {}),
              **({"agent_controllable": True} if agent_controllable else {}),
              **({"hps_window_base": hps_window_base, "hps_window_span": hps_window_span} if hps_window_base else {}),
              **({"tenfoot_uart_only": True} if uart_only else {}),
              "hps_menu_project":str(menu_project) if menu_project else None,
              "hps_menu_program":menu_program_map,"hps_menu_program_sha256":hps.digest(menu_program_map) if menu_program_map else None,
              "menu_assets":{name:{"sha256":hashlib.sha256(raw).hexdigest(),"size":len(raw)} for name,raw in menu_assets.items()},
              "hps_program_platform":program_platform,"hps_program_platform_sha256":hps.digest(program_platform) if program_platform else None,
              "configuration_core_sha256":configuration_map["core_sha256"] if configuration_map else None,
              "configuration_package_sha256":hashlib.sha256(package_archive).hexdigest() if package_archive is not None else None,
              "configuration_package_size":len(package_archive) if package_archive is not None else None,
              "hps_project":str(hps_project) if context else None,
              "classification": "host-only cross-build; not boot or hardware acceptance",
              "firmware_profile_sha256": hashlib.sha256(raw).hexdigest(), "source_sha256": sources,
              "generated_profile_sha256": sha(generated), "generated_serial_profile_sha256": sha(serial_generated), "environment": {k: env[k] for k in ("GOOS", "GOARCH", "GOOSPKG", "GOTOOLCHAIN", "GOMODCACHE", "GOCACHE")},
              "timer_runtime_overlay_sha256": sha(timer_overlay), "compiler_sha256": sha(compiler), "elf_sha256": sha(elf), "command": command,
              "imports": [p["ImportPath"] for p in packages],
              "limitations": ["firmware must supply SD/USB PHY and input clocks plus verified resource reservations",
                              "native installer writes only on the trusted card/partition; hardware installation and power-loss acceptance pending" if writable_storage_plan else ("FAT create/update only with explicit card/file plan; no appliance install or power-loss qualification" if args.program=='sdfile' else "SD scratch writes only with the explicit card plan; no FAT or appliance write qualification") if sd_write_plan else "SD cold card initialization, read-only PIO; SoC PHY setup remains firmware-owned", "USB direct low/full-speed boot keyboard only; Ethernet XGMAC 2.10 static IPv4/1000-full prototype; display is boot-firmware scanout only, no drain or FPGA replacement; physical activation unavailable", "SDM probe is read-only TF-A mailbox v1; no programming, live package identity or containment; SMC bounded return is a firmware obligation"]}
    launcher_ethernet.checked(report, data)
    (output / "result.json").write_text(json.dumps(report, indent=2) + "\n")
    print(f"Cross-built {elf}; hardware not executed")
