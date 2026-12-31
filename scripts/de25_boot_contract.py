#!/usr/bin/env python3
"""Inspect the locked DE25 boot pair and optional HPS build without device access."""
from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
from pathlib import Path
import re
import shlex
import struct
import sys
import zlib

ROOT = Path(__file__).resolve().parents[1]


def load_builder():
    lane = ROOT / "image/de25-nano"
    spec = importlib.util.spec_from_file_location("de25_boot_contract_builder", lane / "build.py")
    builder = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(builder)
    boot_spec = importlib.util.spec_from_file_location("de25_boot_contract_vendor", lane / "boot.py")
    boot = importlib.util.module_from_spec(boot_spec)
    boot_spec.loader.exec_module(boot)
    return builder, boot


def sha(data):
    return hashlib.sha256(data).hexdigest()


def parse_fdt(data):
    """Decode bounded version-17 DTB/FIT properties, including external FIT tails."""
    if len(data) < 40:
        raise ValueError("truncated FDT header")
    magic, total, tree, names, reserve, version, compatible, _, names_size, tree_size = struct.unpack_from(">10I", data)
    if (magic != 0xd00dfeed or version != 17 or compatible > 17 or total > len(data)
            or total < 40 or tree % 4 or reserve % 8 or tree_size % 4
            or not 40 <= reserve < tree <= tree + tree_size <= names <= names + names_size <= total):
        raise ValueError("unsupported FDT header or overlapping sections")
    if reserve + 16 > tree or data[reserve:reserve + 16] != bytes(16):
        raise ValueError("unsupported FDT reservation map; review the pinned boot contract")
    string_table = data[names:names + names_size]
    end = tree + tree_size
    nodes, stack = {}, []

    def string_at(block, offset):
        if not 0 <= offset < len(block):
            raise ValueError("FDT string offset outside section")
        stop = block.find(b"\0", offset)
        if stop < 0:
            raise ValueError("unterminated FDT string")
        return block[offset:stop].decode("ascii"), stop + 1

    while tree + 4 <= end:
        token = struct.unpack_from(">I", data, tree)[0]
        tree += 4
        if token == 1:
            name, used = string_at(data[tree:end], 0)
            tree += (used + 3) & ~3
            if "/" in name or len(stack) >= 128 or (not stack and (name or nodes)):
                raise ValueError("invalid FDT node name or root")
            path = ((stack[-1].rstrip("/") if stack else "") + "/" + name) or "/"
            if path in nodes:
                raise ValueError("duplicate FDT node")
            nodes[path] = {}
            stack.append(path)
        elif token == 2:
            if not stack:
                raise ValueError("unbalanced FDT node")
            stack.pop()
        elif token == 3:
            if not stack or tree + 8 > end:
                raise ValueError("FDT property outside node or truncated")
            size, offset = struct.unpack_from(">II", data, tree)
            tree += 8
            if tree + ((size + 3) & ~3) > end:
                raise ValueError("FDT property outside structure block")
            name, _ = string_at(string_table, offset)
            if not name or name in nodes[stack[-1]]:
                raise ValueError("duplicate or empty FDT property")
            nodes[stack[-1]][name] = data[tree:tree + size]
            tree += (size + 3) & ~3
        elif token == 4:
            continue
        elif token == 9:
            if stack or "/" not in nodes or tree != end:
                raise ValueError("incomplete FDT structure")
            return nodes, total
        else:
            raise ValueError("unknown FDT token")
    raise ValueError("missing FDT end token")


def strings(data):
    if not data or not data.endswith(b"\0"):
        raise ValueError("invalid FDT string property")
    return data[:-1].decode("ascii").split("\0")


def cells(data):
    if len(data) % 4:
        raise ValueError("invalid FDT cell property")
    return list(struct.unpack(">" + "I" * (len(data) // 4), data))


def fit_images(data):
    nodes, total = parse_fdt(data)
    images = {}
    for path, props in nodes.items():
        if not path.startswith("/images/") or path.count("/") != 2:
            continue
        if "data" in props:
            if any(name in props for name in ("data-offset", "data-position", "data-size")):
                raise ValueError("ambiguous FIT payload location")
            payload, start = props["data"], None
        else:
            offsets = [name for name in ("data-offset", "data-position") if name in props]
            if len(offsets) != 1 or len(props.get(offsets[0], b"")) != 4 or len(props.get("data-size", b"")) != 4:
                raise ValueError("unsupported FIT external payload location")
            start = cells(props[offsets[0]])[0]
            if offsets[0] == "data-offset":
                start += (total + 3) & ~3
            size = cells(props["data-size"])[0]
            if start < total or size <= 0 or start + size > len(data):
                raise ValueError("FIT external payload outside file")
            payload = data[start:start + size]
        hashes = [value for name, value in nodes.items()
                  if name.startswith(path + "/") and name.count("/") == 3 and name.rsplit("/", 1)[1].startswith("hash")]
        if not hashes:
            raise ValueError("FIT payload has no hash")
        for item in hashes:
            algorithm = strings(item["algo"])
            if algorithm == ["crc32"]:
                actual = struct.pack(">I", zlib.crc32(payload) & 0xffffffff)
            elif algorithm == ["sha256"]:
                actual = hashlib.sha256(payload).digest()
            else:
                raise ValueError("unsupported FIT payload hash")
            if actual != item.get("value"):
                raise ValueError("FIT payload hash differs")
        images[path.rsplit("/", 1)[1]] = {
            "data": payload, "size": len(payload), "sha256": sha(payload), "file_offset": start,
            "type": strings(props["type"])[0],
            "load": cells(props["load"]) if "load" in props else [],
            "entry": cells(props["entry"]) if "entry" in props else [],
        }
    if not images:
        raise ValueError("FIT has no images")
    return nodes, images


def tree_summary(data):
    nodes, _ = parse_fdt(data)
    aliases = {name: strings(value)[0] for name, value in nodes.get("/aliases", {}).items()}
    serial = aliases.get("serial0")
    ethernet = aliases.get("ethernet0")
    if serial not in nodes or ethernet not in nodes:
        raise ValueError("DE25 serial0/ethernet0 aliases are missing")
    regions, bridges, firmware = [], [], []
    for path, props in nodes.items():
        compatible = strings(props["compatible"]) if "compatible" in props else []
        if "fpga-region" in compatible:
            regions.append({"path": path, "ranges": cells(props["ranges"]) if "ranges" in props else None,
                            "children": sorted(name for name in nodes if name.startswith(path + "/"))})
        if any("fpga-bridge" in name for name in compatible):
            bridges.append({"path": path, "compatible": compatible})
        if any(name in compatible for name in ("intel,agilex5-svc", "intel,agilex5-soc-fpga-mgr", "arm,psci-1.0")):
            firmware.append({"path": path, "compatible": compatible,
                             "method": strings(props["method"])[0] if "method" in props else None})
    memory = [{"path": path, "reg_cells": cells(props["reg"])} for path, props in nodes.items()
              if props.get("device_type") == b"memory\0" and "reg" in props]
    return {"model": strings(nodes["/"]["model"])[0], "compatible": strings(nodes["/"]["compatible"]),
            "serial0": {"path": serial, "status": strings(nodes[serial].get("status", b"okay\0"))[0],
                        "reg_cells": cells(nodes[serial]["reg"])},
            "ethernet0": {"path": ethernet, "status": strings(nodes[ethernet].get("status", b"okay\0"))[0],
                          "reg_cells": cells(nodes[ethernet]["reg"])},
            "chosen": {name: strings(value) for name, value in nodes.get("/chosen", {}).items()
                       if name in ("stdout-path", "bootargs")},
            "memory": memory, "fpga_regions": regions, "fpga_bridge_nodes": bridges,
            "firmware_interfaces": firmware}


def split_uboot_commands(script):
    """Split U-Boot hush commands on unquoted semicolons and line boundaries."""
    raw_commands, current = [], []
    quote = None
    escaped = False
    comment = False

    def finish():
        raw = "".join(current).strip()
        current.clear()
        if raw:
            try:
                tokens = shlex.split(raw, comments=False, posix=True)
            except ValueError as error:
                raise ValueError("malformed boot-script command") from error
            if tokens:
                raw_commands.append(tokens)

    for character in script:
        if comment:
            if character in "\r\n":
                comment = False
                finish()
            continue
        if escaped:
            current.append(character)
            escaped = False
            continue
        if character == "\\":
            current.append(character)
            escaped = True
            continue
        if quote:
            current.append(character)
            if character == quote:
                quote = None
            continue
        if character in ("'", '"'):
            current.append(character)
            quote = character
        elif character == "#" and (not current or current[-1].isspace()):
            comment = True
        elif character in ";\r\n":
            finish()
        else:
            current.append(character)
    if quote or escaped:
        raise ValueError("malformed boot-script command")
    finish()
    return raw_commands


def parse_uboot_mmroot(data):
    """Read the exact NUL-delimited mmcroot default, never a longer key suffix."""
    values = [entry[len(b"mmcroot="):]
              for entry in data.split(b"\0") if entry.startswith(b"mmcroot=")]
    if len(values) != 1:
        raise ValueError("U-Boot root-device environment is missing or ambiguous")
    try:
        value = values[0].decode("ascii")
    except UnicodeDecodeError as error:
        raise ValueError("U-Boot root-device environment is not ASCII") from error
    if not value:
        raise ValueError("U-Boot root-device environment is empty")
    return value


# Firmware of FES's flash contents (Quartus 26.3.0), as the chip reports it. New
# contents from another Quartus version need the new number here and in
# image/de25-nano/start-script-test/ask-firmware.S.
FES_FLASH_FIRMWARE = 0x1A0300

# image/de25-nano/start-script-test/ask-firmware.S, assembled: "go" leaves the
# version of the chip's running firmware in the last word pair, 0 for no answer.
# U-Boot has no command of its own for this question.
ASK_FIRMWARE = (
    0xA9BF53F3, 0x52800073, 0x528003E0, 0x72B84000, 0xD2800001, 0xD2800002,
    0xD4000003, 0xB4000160, 0x71000673, 0x54000160, 0xD53BE000, 0xD53BE034,
    0x8B400A94, 0xD5033FDF, 0xD53BE020, 0xEB14001F, 0x54FFFFA3, 0x17FFFFF1,
    0x100000C0, 0xB9000001, 0xA8C153F3, 0x52800000, 0xD65F03C0, 0xD503201F,
    0x00000000, 0x00000000,
)
ASK_FIRMWARE_ADDRESS = 0x82000000
ASK_FIRMWARE_ANSWER = ASK_FIRMWARE_ADDRESS + 4 * len(ASK_FIRMWARE) - 8


def _write_ask_firmware() -> str:
    pairs = zip(ASK_FIRMWARE[::2], ASK_FIRMWARE[1::2], strict=True)
    return "".join(
        f"                mw.q {ASK_FIRMWARE_ADDRESS + 8 * index:x} {high:08x}{low:08x};\n"
        for index, (low, high) in enumerate(pairs)
    )


# A board with the factory flash starts the FPGA before the processor. Then
# loading the splash or a core can't work and could hang, so the script leaves
# out the splash and switches off Linux's FPGA manager; Linux, SSH and the flash
# setup still run. The board itself answers, since a card can move to another:
# - The FPGA is not configured (system manager's FPGA_CONFIG, bits 0 and 1): the
#   processor started first. So it is at every power-on with FES's flash.
# - It is configured: either the FPGA started first, or this is a restart with a
#   core still loaded. The chip runs the firmware that it read from the flash at
#   power-on, so its version tells them apart, also between the flash change and
#   switching the power off.
# - No answer in three tries: only the splash is left out. A finished board keeps
#   its cores, and on a factory board Linux runs with the manager on, too.
_OURS = f"{FES_FLASH_FIRMWARE:x}"
START_ORDER_CHECK = (
    f'        setenv fes_fpga_firmware {_OURS};\n'
    '        setenv fes_fpga_ready 0;\n'
    '        setexpr.l fes_fpga_ready *0x10d120dc "&" 3;\n'
    '        if test ${fes_fpga_ready} = 3; then\n'
    '                setenv fes_fpga_firmware 0;\n'
    + _write_ask_firmware() +
    '                dcache flush;\n'
    '                icache flush;\n'
    f'                go {ASK_FIRMWARE_ADDRESS:x};\n'
    f'                setexpr.l fes_fpga_firmware *0x{ASK_FIRMWARE_ANSWER:x} "&" ffffff;\n'
    '                echo "FPGA configured before U-Boot, firmware ${fes_fpga_firmware}";\n'
    '        fi;\n'
)
_SPLASH = (
    '        if fatload mmc 0:1 ${kernel_addr_r} splash.rbf; then\n'
    '                fpga load 0 ${kernel_addr_r} ${filesize};\n'
    '        fi;\n'
)
SPLASH_UNLESS_FPGA_FIRST = (
    f'        if test ${{fes_fpga_firmware}} = {_OURS}; then\n'
    + "".join("        " + line for line in _SPLASH.splitlines(keepends=True)) +
    '        fi;\n'
)
NO_MANAGER_IF_FPGA_FIRST = (
    f'        if test ${{fes_fpga_firmware}} != {_OURS} -a ${{fes_fpga_firmware}} != 0; then\n'
    '                fdt addr ${fdt_addr_r};\n'
    '                fdt resize 1000;\n'
    '                fdt set /firmware/svc/fpga-mgr status disabled;\n'
    '        fi;\n'
)


def _without_start_order(script):
    """Take out the start order's parts, which are only known word for word."""
    parts = (START_ORDER_CHECK, SPLASH_UNLESS_FPGA_FIRST, NO_MANAGER_IF_FPGA_FIRST)
    if "fes_fpga" not in script:
        return script
    places = [script.find(part) for part in parts]
    if any(script.count(part) != 1 for part in parts) or places != sorted(places):
        raise ValueError("boot script start order parts differ")
    if not script[:places[2]].endswith("fatload mmc 0:1 ${fdt_addr_r} socfpga_agilex5_de25_nano.dtb;\n"):
        raise ValueError("boot script changes the device tree before loading it")
    for part, plain in zip(parts, ("", _SPLASH, ""), strict=True):
        script = script.replace(part, plain)
    if "fes_fpga" in script:
        raise ValueError("boot script start order parts differ")
    return script


def inspect_boot_script(script, mmroot, *, allow_boot_splash=False):
    """Resolve direct boot commands and report the effective bridge/root handoff."""
    environment = {"mmcroot": mmroot}
    bridge_state = None
    bootargs_command_seen = False
    mmc_rescan_seen = False
    splash_enabled = False
    loaded_images = {}
    booti_count = 0
    exit_count = 0

    def expand(value):
        pattern = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)")

        def substitute(match):
            name = match.group(1) or match.group(2)
            if name not in environment:
                raise ValueError("boot script references an unknown environment entry: " + name)
            return environment[name]

        return pattern.sub(substitute, value)

    parsed = split_uboot_commands(_without_start_order(script) if allow_boot_splash else script)
    commands = []
    inside_target_block = False
    waiting_for_then = False
    inside_splash_if = False
    waiting_splash_then = False
    splash_block_seen = False
    splash_commands = []
    target_block_count = 0
    for tokens in parsed:
        if inside_target_block and waiting_for_then:
            if tokens != ["then"]:
                raise ValueError("boot script target condition is missing then")
            waiting_for_then = False
        elif inside_splash_if:
            if waiting_splash_then:
                if tokens != ["then"]:
                    raise ValueError("boot script splash condition is missing then")
                waiting_splash_then = False
            elif tokens == ["fi"]:
                if splash_commands != [["fpga", "load", "0", "${kernel_addr_r}", "${filesize}"]]:
                    raise ValueError("boot script splash block differs")
                inside_splash_if = False
                commands.append(["__fes_splash_load__"])
            elif tokens[0] in ("if", "then"):
                raise ValueError("boot script splash block has unexpected control flow")
            else:
                splash_commands.append(tokens)
        elif tokens[0] == "if":
            if not inside_target_block:
                if tokens != ["if", "test", "${target}", "=", "mmc0"]:
                    raise ValueError("boot script target condition differs")
                inside_target_block = True
                waiting_for_then = True
                target_block_count += 1
            else:
                if not allow_boot_splash:
                    raise ValueError("boot script target condition differs")
                if splash_block_seen:
                    raise ValueError("boot script has duplicate splash block")
                if tokens != ["if", "fatload", "mmc", "0:1", "${kernel_addr_r}", "splash.rbf"]:
                    raise ValueError("boot script splash condition differs")
                inside_splash_if = True
                waiting_splash_then = True
                splash_block_seen = True
                splash_commands = []
        elif tokens == ["then"]:
            raise ValueError("boot script has an unmatched then")
        elif tokens == ["fi"]:
            if not inside_target_block:
                raise ValueError("boot script has an unmatched fi")
            inside_target_block = False
        elif inside_target_block:
            commands.append(tokens)
        elif tokens[0] == "echo":
            continue
        else:
            raise ValueError("boot script command is outside the expected MMC boot branch")
    if (inside_target_block or waiting_for_then or inside_splash_if or
            waiting_splash_then or target_block_count != 1):
        raise ValueError("boot script is missing its MMC boot branch")

    for index, tokens in enumerate(commands):
        name = tokens[0]
        if name == "__fes_splash_load__":
            if bridge_state is not None:
                raise ValueError("boot script with splash must not enable or disable FPGA bridges")
            if not mmc_rescan_seen or loaded_images or bootargs_command_seen:
                raise ValueError("boot script splash load must follow mmc rescan and precede Image")
            splash_enabled = True
        elif name == "bridge":
            if len(tokens) != 2 or tokens[1] not in {"enable", "disable"}:
                raise ValueError("boot script bridge command is malformed")
            bridge_state = tokens[1]
        elif name == "setenv":
            if len(tokens) < 2:
                raise ValueError("boot script setenv command is malformed")
            variable = tokens[1]
            if len(tokens) == 2:
                environment.pop(variable, None)
            else:
                environment[variable] = expand(" ".join(tokens[2:]))
            if variable == "bootargs":
                bootargs_command_seen = len(tokens) > 2
        elif name == "echo":
            continue
        elif name == "mmc":
            if tokens != ["mmc", "rescan"]:
                raise ValueError("boot script MMC command differs")
            mmc_rescan_seen = True
        elif name == "fatload":
            if tokens == ["fatload", "mmc", "0:1", "${kernel_addr_r}", "Image"]:
                loaded_images["${kernel_addr_r}"] = "Image"
            elif tokens == ["fatload", "mmc", "0:1", "${fdt_addr_r}", "socfpga_agilex5_de25_nano.dtb"]:
                loaded_images["${fdt_addr_r}"] = "socfpga_agilex5_de25_nano.dtb"
            else:
                raise ValueError("boot script FAT load command differs")
        elif name == "booti":
            booti_count += 1
            if tokens != ["booti", "${kernel_addr_r}", "-", "${fdt_addr_r}"]:
                raise ValueError("boot script Linux handoff command differs")
        elif name == "exit":
            if tokens != ["exit"]:
                raise ValueError("boot script exit command differs")
            exit_count += 1
        else:
            raise ValueError("boot script uses unsupported command: " + name)

    expected_bootargs = f"console=ttyS0,115200 root={mmroot} rw rootwait"
    allowed_bootargs = (expected_bootargs, f"{expected_bootargs} panic=30") if splash_enabled else (expected_bootargs,)
    effective_bootargs = environment.get("bootargs")
    if splash_enabled:
        if bridge_state is not None:
            raise ValueError("boot script with splash must not enable or disable FPGA bridges")
    elif bridge_state != "enable":
        raise ValueError("boot script does not leave FPGA bridges enabled")
    if not bootargs_command_seen or effective_bootargs not in allowed_bootargs:
        raise ValueError("boot script final bootargs differ")
    if loaded_images != {"${kernel_addr_r}": "Image",
                         "${fdt_addr_r}": "socfpga_agilex5_de25_nano.dtb"}:
        raise ValueError("boot script does not load the pinned Linux kernel and DE25 device tree")
    if (len(commands) < 2 or booti_count != 1 or exit_count != 1
            or commands[-2][0] != "booti" or commands[-1] != ["exit"]):
        raise ValueError("boot script must have one final Linux handoff")
    root = re.search(r"(?:^|\s)root=([^\s]+)(?:$|\s)", effective_bootargs)
    if root is None or root.group(1) != mmroot:
        raise ValueError("boot script effective root differs from U-Boot environment")
    result = {"bridge_state": bridge_state,
              "overrides_chosen_bootargs": bootargs_command_seen,
              "root_device": root.group(1)}
    if splash_enabled:
        result["boot_splash"] = {
            "enabled": True,
            "filename": "splash.rbf",
            "load_addr": "${kernel_addr_r}",
            "fpga_device": 0,
        }
    return result


def inspect_boot(directory, lock, boot, *, allow_boot_splash=False):
    boot._verify_prepared_boot(directory, lock)

    def pinned_bytes(name):
        data = boot.regular_file(directory / name).read_bytes()
        expected = next(item for item in lock["boot_files"] if item["name"] == name)
        if len(data) != expected["size"] or sha(data) != expected["sha256"]:
            raise ValueError("decoded boot bytes differ from lock: " + name)
        return data

    linux = tree_summary(pinned_bytes("socfpga_agilex5_de25_nano.dtb"))
    if (linux["model"] != "SoCFPGA Agilex5 Terasic DE25-Nano"
            or "intel,socfpga-agilex5" not in linux["compatible"]
            or linux["serial0"]["path"] != "/soc@0/serial@10c02100"
            or linux["ethernet0"]["path"] != "/soc@0/ethernet@10810000"
            or linux["serial0"]["status"] != "okay" or linux["ethernet0"]["status"] != "okay"):
        raise ValueError("pinned DE25 device-tree boot contract differs")
    script_nodes, script_images = fit_images(pinned_bytes("boot.scr.uimg"))
    script_name = strings(script_nodes["/images"]["default"])[0]
    script = script_images[script_name]["data"].decode("ascii")
    if script_images[script_name]["type"] != "script":
        raise ValueError("pinned boot script contract differs")
    fit_nodes, images = fit_images(pinned_bytes("u-boot.itb"))
    selected = strings(fit_nodes["/configurations"]["default"])[0]
    config = fit_nodes["/configurations/" + selected]
    roles = {name: strings(config[name]) for name in ("firmware", "loadables", "fdt")}
    if roles != {"firmware": ["atf"], "loadables": ["uboot"], "fdt": ["fdt-0"]}:
        raise ValueError("pinned U-Boot FIT configuration differs")
    for references in roles.values():
        if any(name not in images for name in references):
            raise ValueError("FIT configuration references missing image")
    mmroot = parse_uboot_mmroot(images["uboot"]["data"])
    handoff = inspect_boot_script(script, mmroot, allow_boot_splash=allow_boot_splash)
    if handoff["root_device"] != "/dev/mmcblk0p2":
        raise ValueError("U-Boot root-device environment differs")
    uboot_tree = tree_summary(images["fdt-0"]["data"])
    boot_script_info = {"sha256": script_images[script_name]["sha256"], "text": script,
                        "enables_fpga_bridges": handoff["bridge_state"] == "enable",
                        "overrides_chosen_bootargs": handoff["overrides_chosen_bootargs"]}
    if "boot_splash" in handoff:
        boot_script_info["boot_splash"] = handoff["boot_splash"]
    return {"linux_device_tree": linux, "uboot_device_tree": uboot_tree,
            "fit_configuration": {"name": selected, **roles},
            "fit_images": {name: {key: value for key, value in image.items() if key != "data"}
                           for name, image in images.items()},
            "boot_script": boot_script_info,
            "root_device": handoff["root_device"], "cpu_mailbox_address": "not-established",
            "memory_size": "raw DT declarations; runtime memory banks require board observation"}


def inspect_hps(directory, lock, boot):
    inputs_path, build_path = directory / "inputs.json", directory / "build.json"
    inputs_bytes = boot.regular_file(inputs_path).read_bytes()
    inputs = json.loads(inputs_bytes)
    build = json.loads(boot.regular_file(build_path).read_bytes())
    if (inputs.get("vendor_archive_sha256") != lock["resources"]["sha256"]
            or inputs.get("source_classification") != "committed"
            or inputs.get("fes_revision") != build.get("fes_revision")
            or not re.fullmatch(r"[a-f0-9]{40}", build.get("fes_revision", ""))
            or build.get("board") != "de25_nano" or build.get("device") != "A5EB013BB23BE4SCS"
            or build.get("diagnostic_only") is not True or build.get("inputs_sha256") != sha(inputs_bytes)
            or build.get("artifact") != "project/output_files/golden_top.sof"):
        raise ValueError("HPS build receipt or vendor identity differs")
    sof = boot.regular_file(directory / build["artifact"])
    handoff_name = "output_files/hps_bootloader_handoff.bin"
    handoff = boot.regular_file(directory / "project" / handoff_name)
    sof_bytes, handoff_bytes = sof.read_bytes(), handoff.read_bytes()
    if (sha(sof_bytes) != build["sha256"] or sha(handoff_bytes) !=
            build["generated_handoff_and_sdc_sha256"].get(handoff_name)):
        raise ValueError("HPS SOF or handoff differs from build receipt")
    if handoff_bytes[:4] != b"BOOT":
        raise ValueError("unsupported HPS handoff header")
    return {"fes_revision": build["fes_revision"], "sof_sha256": build["sha256"],
            "handoff_sha256": sha(handoff_bytes), "handoff_size": len(handoff_bytes),
            "vendor_archive_sha256": inputs["vendor_archive_sha256"],
            "mailbox_relative_offset": inputs["mailbox_peripheral_offset"],
            "cpu_mailbox_address": "not-established", "factory_boot_pairing": "not-qualified",
            "reason": "The resource GHRD build has no established provenance to the BSP factory QSPI image."}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image-output", type=Path, default=ROOT / "out/de25-nano-linux")
    parser.add_argument("--hps-output", type=Path)
    parser.add_argument("--output", type=Path, help="new JSON report path; existing reports are refused")
    args = parser.parse_args(argv)
    try:
        builder, boot = load_builder()
        # verify_receipt imports the lane's boot module, not this inspector.
        sys.path.insert(0, str(ROOT / "image/de25-nano"))
        receipt = builder.verify_receipt(args.image_output)
        lock = boot.load_lock()
        result = {"format": 1, "board": "de25-nano", "classification": "host-only-boot-contract",
                  "inspector_sha256": sha(Path(__file__).read_bytes()),
                  "image_producer": receipt["fes_revision"], "image_sha256": receipt["files"]["fes-de25-nano.img"],
                  "factory_qspi_sha256": next(item["sha256"] for item in lock["factory_boot"]
                                              if item["role"] == "factory-qspi-boot-dependency"),
                  "boot": inspect_boot(args.image_output / "vendor-boot", lock, boot),
                  "hardware_boot": "not-run"}
        if args.hps_output:
            result["hps_build"] = inspect_hps(args.hps_output, lock, boot)
        serialized = json.dumps(result, indent=2, sort_keys=True) + "\n"
        if args.output:
            args.output.parent.mkdir(parents=True, exist_ok=True)
            with args.output.open("x") as target:
                target.write(serialized)
        else:
            print(serialized, end="")
        return 0
    except (OSError, ValueError, KeyError, struct.error, UnicodeError) as error:
        parser.exit(1, "de25-boot-contract: " + str(error) + "\n")


if __name__ == "__main__":
    raise SystemExit(main())
