#!/usr/bin/env python3
"""Run the DE25-Nano start script in a real U-Boot in a virtual machine.

The virtual machine has an SD card and memory where the board has them. A small
monitor at EL3 answers the start script's question for the chip's firmware, and
a small program stands in for Linux and shows the device tree that it got. The
board's register that tells whether the FPGA is configured doesn't exist there,
so the script reads a place in memory instead. That is the only change to it.

--uboot is an output directory of the board's U-Boot source, built as the README
beside this file says. Everything else is made here, in --work.
"""
import argparse
import concurrent.futures
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import threading

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[2]))
from scripts import de25_boot_contract as contract  # noqa: E402
from scripts import de25_boot_script as boot_script  # noqa: E402

REGISTER, SIM = "*0x10d120dc", 0x90000000
OURS, FACTORY = contract.FES_FLASH_FIRMWARE, 0x00190101
MANAGER = "/firmware/svc/fpga-mgr"
SPLASH = bytes(12345)
# name: register, monitor (status, firmware, tries without answer), expected
# (questions, splash loads, manager on), other settings
CASES = {
    "finished board, power on": (0, (0, OURS, 0), (0, 1, True), {}),
    "finished board, power on, other bits set": (0xFFFFFFFC, (0, OURS, 0), (0, 1, True), {}),
    "finished board, FPGA half configured": (1, (0, OURS, 0), (0, 1, True), {}),
    "finished board, restart with a core": (3, (0, OURS, 0), (1, 1, True), {}),
    "finished board, restart, other bits set": (0xFFFFFFFF, (0, 0x5A000000 | OURS, 0), (1, 1, True), {}),
    "finished board, restart, answers at the second try": (3, (0, OURS, 1), (2, 1, True), {}),
    "finished board, restart, answers at the third try": (3, (0, OURS, 2), (3, 1, True), {}),
    "finished board, restart, no answer": (3, (0, OURS, 9), (3, 0, True), {}),
    "factory flash": (3, (0, FACTORY, 0), (1, 0, False), {}),
    "factory flash, answers at the third try": (3, (0, FACTORY, 2), (3, 0, False), {}),
    "factory flash, newer firmware": (3, (0, OURS + 1, 0), (1, 0, False), {}),
    "configured, the monitor refuses": (3, (2, OURS, 0), (3, 0, True), {}),
    "configured, unknown call": (3, (0xFFFFFFFF, OURS, 0), (3, 0, True), {}),
    "configured, empty answer": (3, (0, 0, 0), (1, 0, True), {}),
    "wrong choice: factory flash taken as finished, splash fails":
        (3, (0, OURS, 0), (1, 1, True), {"env": "setenv sim_fpga_fails 1;"}),
    "wrong choice: factory flash, register reads 0, splash fails":
        (0, (0, FACTORY, 0), (0, 1, True), {"env": "setenv sim_fpga_fails 1;"}),
    "saved settings from before":
        (0, (0, OURS, 0), (0, 1, True), {"env": "setenv fes_fpga_firmware 190101; setenv fes_fpga_ready 3;"}),
    "no splash on the card": (0, (0, OURS, 0), (0, 0, True), {"splash": False}),
    "factory flash, device tree without the manager": (3, (0, FACTORY, 0), (1, 0, None), {"manager": False}),
}


def run(*command, **options):
    return subprocess.run([str(item) for item in command], check=True, **options)


def assemble(options, name, address):
    elf, binary = options.work / f"{name}.elf", options.work / f"{name}.bin"
    run(options.cross + "gcc", "-nostdlib", "-static", f"-Wl,-Ttext={address:#x},--build-id=none",
        "-o", elf, HERE / f"{name}.S")
    run(options.cross + "objcopy", "-O", "binary", "-j", ".text", elf, binary)
    return binary.read_bytes()


def make_card(path, files):
    with path.open("wb") as stream:
        stream.truncate(64 << 20)
    run("/sbin/sfdisk", "-q", path, input=b"label: dos\nstart=2048,type=c\n")
    run("mformat", "-F", "-i", f"{path}@@1M")
    for source, name in files:
        run("mcopy", "-i", f"{path}@@1M", source, f"::{name}")


def start(case, number, options):
    register, monitor, expected, settings = CASES[case]
    work = options.work / str(number)
    work.mkdir()
    text = boot_script.BOOT_SCRIPT_TEXT
    if text.count(REGISTER) != 1:
        raise ValueError("the start script reads the register in another way")
    (work / "script").write_text(text.replace(REGISTER, f"*{SIM + 16:#x}"))
    # Same bytes as the card's boot.scr.uimg apart from that address and the sum.
    (work / "boot.scr").write_bytes(boot_script.encode_fit((work / "script").read_text()))
    tree = options.dtb.read_bytes()
    if not settings.get("manager", True):
        node = struct.pack(">I", 1) + b"fpga-mgr\0"
        if tree.count(node) != 1:
            raise ValueError("the device tree has no manager, or several")
        tree = tree.replace(node, node.replace(b"mgr", b"xxx"))
    (work / "dtb").write_bytes(tree)
    files = [(options.work / "kernel.bin", "Image"), (work / "dtb", "socfpga_agilex5_de25_nano.dtb"),
             (work / "boot.scr", "boot.scr.uimg")]
    if settings.get("splash", True):
        files.append((options.work / "splash", "splash.rbf"))
    make_card(work / "card.img", files)
    lines = [f"mw.l {SIM + 4 * index:x} {value:x}" for index, value in enumerate((*monitor, 0, register))]
    lines += ["setenv kernel_addr_r 0x82000000; setenv fdt_addr_r 0x86000000; setenv scriptaddr 0x81000000",
              "setenv mmcroot /dev/mmcblk0p2; setenv target mmc0; setenv fdt_high; setenv initrd_high",
              settings.get("env", "true"),
              "fatload mmc 0:1 ${scriptaddr} boot.scr.uimg; source ${scriptaddr}; echo SCRIPT ENDED"]
    process = subprocess.Popen(
        ["qemu-system-aarch64", "-M", "virt,secure=on,virtualization=on", "-cpu", "cortex-a76", "-m", "3G",
         "-nographic", "-monitor", "none", "-nic", "none", "-semihosting", "-bios", str(options.work / "monitor.bin"),
         "-device", f"loader,file={options.uboot / 'u-boot.bin'},addr=0x60000000,force-raw=on",
         "-drive", f"if=none,id=card,format=raw,file={work / 'card.img'}",
         "-device", "sdhci-pci", "-device", "sd-card,drive=card"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    timer = threading.Timer(options.seconds, process.kill)
    timer.start()
    log = bytearray()
    while byte := process.stdout.read(1):
        log += byte
        if log.endswith(b"\nSCRIPT ENDED"):
            break
        # One line at each prompt: the serial port drops what comes too early.
        if log.endswith(b"\n=> ") and lines:
            process.stdin.write(lines.pop(0).encode() + b"\n")
            process.stdin.flush()
    timer.cancel()
    process.kill()
    process.wait()
    (options.work / f"{number}.log").write_bytes(log)
    shutil.rmtree(work)
    return judge(log.decode("ascii", "replace").replace("\r", ""), expected)


def judge(log, expected):
    questions, splashes, manager = expected
    linux = re.search(r"^LINUX ([0-9a-f]+)$", log, re.M)
    if not linux:
        return "Linux did not start"
    if "SIM wrong question" in log:
        return "the monitor got another question"
    tree = bytearray.fromhex(linux[1])
    # U-Boot reserves the tree's own memory, which parse_fdt doesn't read.
    reserve = struct.unpack_from(">I", tree, 16)[0]
    tree[reserve:reserve + 16] = bytes(16)
    nodes, _ = contract.parse_fdt(bytes(tree))
    found = {
        "questions": (log.count("\nSIM question\n"), questions),
        "splash loads": (log.count(f"\nSIM fpga load 0 0x82000000 {len(SPLASH):x}\n"), splashes),
        "bootargs": (nodes["/chosen"]["bootargs"], b"console=ttyS0,115200 root=/dev/mmcblk0p2 rw rootwait panic=30\0"),
        "manager": (nodes.get(MANAGER, {"status": None}).get("status", b"okay\0"),
                    {True: b"okay\0", False: b"disabled\0", None: None}[manager]),
    }
    return "; ".join(f"{name}: {got!r} instead of {want!r}" for name, (got, want) in found.items() if got != want)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--uboot", required=True, type=Path)
    parser.add_argument("--cross", required=True, help="prefix of an AArch64 compiler")
    parser.add_argument("--dtb", required=True, type=Path, help="the card's device tree")
    parser.add_argument("--work", required=True, type=Path, help="new directory")
    parser.add_argument("--jobs", type=int, default=4)
    parser.add_argument("--seconds", type=int, default=300, help="limit for one case")
    options = parser.parse_args()
    options.work.mkdir()
    program = assemble(options, "ask-firmware", contract.ASK_FIRMWARE_ADDRESS)
    words = struct.unpack(f"<{len(program) // 4}I", program)
    count = len(contract.ASK_FIRMWARE)
    if words[:count] != contract.ASK_FIRMWARE or set(words[count:]) - {0xD503201F}:
        raise SystemExit("the start script's words differ from ask-firmware.S")
    assemble(options, "monitor", 0)
    assemble(options, "kernel", 0)
    (options.work / "splash").write_bytes(SPLASH)
    failed = 0
    with concurrent.futures.ThreadPoolExecutor(options.jobs) as pool:
        waiting = {pool.submit(start, case, number, options): (number, case) for number, case in enumerate(CASES)}
        for done in concurrent.futures.as_completed(waiting):
            problem = done.result()
            failed += bool(problem)
            print("FAIL" if problem else "ok  ", *waiting[done], problem, flush=True)
    print(f"{len(CASES) - failed} of {len(CASES)} passed")
    return failed != 0


if __name__ == "__main__":
    raise SystemExit(main())
