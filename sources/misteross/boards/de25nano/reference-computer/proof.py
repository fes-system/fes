#!/usr/bin/env python3
"""Run the runtime's DE25 computer and PR control clients against the reference computer RTL."""
import argparse
import concurrent.futures
import importlib.util
import json
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[2]
ROOT = MISTEROSS.parents[1]
RUNTIME = ROOT / "sources/libmister-runtime"
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))
from scripts.verilator_waivers import lint_config  # noqa: E402
from scripts.z80asm import Assembler  # noqa: E402

SCENARIOS = ("session", "media-bounds", "wrong-build", "bad-signature", "missing-ack", "late-ack",
             "post-write-reset", "ambiguous-write", "held-word-change", "stray-write",
             "late-reset", "slot-program-failure", "slot-wrong-persona", "slot-ambiguous-write",
             "slot-missing-response")
BOARD = MISTEROSS / "boards/de25nano"
COMMON = MISTEROSS / "cores/fes-common"
COMPUTER = BOARD / "zx81-hps/fes_de25_computer.v"
RTL = (HERE / "reference_computer.sv", HERE / "reference_machine.sv", HERE / "reference_personas.v",
       BOARD / "link-proof/fpga/shell.v", BOARD / "shared-rtl/fes_computer_mailbox.v",
       MISTEROSS / "cores/fes-ramtest/rtl/ram_font.v",
       *(COMMON / "rtl/z80" / (name + ".sv") for name in
         ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos")))
INCLUDES = (HERE, BOARD / "link-proof", BOARD / "zx81-hps", COMMON / "generated")
RUNTIME_SOURCES = tuple(RUNTIME / "src/native" / name for name in ("de25_computer.cpp", "de25_pr_control.cpp"))


def run(command, log, timeout=300, **options):
    result = subprocess.run([str(part) for part in command], stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            timeout=timeout, **options)
    log.write_bytes(result.stdout + result.stderr)
    if result.returncode:
        raise ValueError(f"{Path(command[0]).name} exited {result.returncode}; see {log}\n"
                         + result.stderr.decode(errors="replace")[-2000:])
    return result.stdout


def transport_slice():
    """The shared register transport, cut from the file it still shares with the ZX81."""
    spec = importlib.util.spec_from_file_location("reference_transport", BOARD / "machine/transport.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.transport(COMPUTER.read_bytes())[0]


def write_firmware(path):
    image = Assembler().assemble(HERE / "monitor.asm", 1024)
    path.write_text("".join(f"{byte:02x}\n" for byte in image))


def require_static_aarch64(path):
    data = path.read_bytes()
    if data[:6] != b"\x7fELF\x02\x01" or struct.unpack_from("<H", data, 18)[0] != 183:
        raise ValueError("expected a little-endian AArch64 client")
    offset = struct.unpack_from("<Q", data, 32)[0]
    size, count = struct.unpack_from("<HH", data, 54)
    if any(struct.unpack_from("<I", data, offset + n * size)[0] == 3 for n in range(count)):
        raise ValueError("the AArch64 client must be static")


def validate(result, scenario):
    """A pass must also show that the scenario did its work."""
    if result.get("scenario") != scenario or result.get("result") != "passed":
        raise ValueError(f"{scenario}: wrong result {result}")
    if scenario == "session":
        if (result["selections"] != 3 or result["loaded_bytes"] != 16375 or result["frames"] < 2
                or not 100 <= result["interrupted_bytes"] < result["loaded_bytes"]):
            raise ValueError(f"incomplete session: {result}")
    elif result["loaded_bytes"] or result["frames"]:
        raise ValueError(f"{scenario}: unexpected session evidence {result}")


def scenario_result(server, client, architecture, scenario, build_id, output):
    logs = output / "logs"
    with tempfile.TemporaryDirectory(prefix="fes-reference-") as directory:
        endpoint = Path(directory) / "socket"
        with (logs / f"{architecture}-{scenario}-server.log").open("wb") as log:
            process = subprocess.Popen([str(server), str(endpoint), "+verilator+rand+reset+2", "+verilator+seed+41"],
                                       cwd=output, stdout=log, stderr=subprocess.STDOUT)
            try:
                limit = time.monotonic() + 15
                while not endpoint.exists():
                    if process.poll() is not None or time.monotonic() > limit:
                        raise ValueError(f"the RTL server did not start; see {log.name}")
                    time.sleep(0.01)
                try:
                    text = run([*client, endpoint, scenario, build_id],
                               logs / f"{architecture}-{scenario}-client.log", timeout=1200)
                except ValueError as error:
                    raise ValueError(f"{architecture} {scenario}: {error}{Path(log.name).read_text()[-2000:]}") from None
                result = json.loads(text)
                validate(result, scenario)
                if process.wait(timeout=10):
                    raise ValueError(f"the RTL server failed; see {log.name}")
                return dict(architecture=architecture, **result)
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait()


def execute(args):
    output = args.output.resolve()
    output.mkdir(parents=True)
    logs = output / "logs"
    logs.mkdir()
    write_firmware(output / "reference_monitor.hex")
    transport = output / "fes_de25_computer_transport.v"
    transport.write_bytes(transport_slice())
    observers = output / "read-only-observers.vlt"
    observers.write_text('`verilator_config\npublic_flat_rd -module "*" -var "*"\n')
    flags = ["-O2", "-I" + str(RUNTIME / "src"), "-I" + str(RUNTIME / "include")]
    run([args.verilator, *lint_config(args.verilator), "--cc", "--exe", "--build", "-j", "2", observers,
         "-O3", "--x-initial", "unique", "--top-module", "reference_sim", "-GBUILD_ID=128'h" + args.build_id,
         "-Wno-UNOPTFLAT", "-Wno-CASEINCOMPLETE", "-Wno-WIDTHTRUNC", "-Wno-WIDTHEXPAND", "-Wno-PINCONNECTEMPTY",
         "-Wno-IMPLICITSTATIC", "-Wno-CASEX",
         *("-I" + str(path) for path in INCLUDES), "-MAKEFLAGS", "OPT_FAST=-O3", "-CFLAGS", " ".join(flags),
         "--Mdir", output / "obj", *RTL, transport, HERE / "cosim/sim_top.sv", HERE / "cosim/server.cpp"],
        logs / "rtl-build.log", timeout=600)
    server = output / "obj/Vreference_sim"
    build = ["-std=c++14", "-Wall", "-Wextra", "-Werror", "-pthread", *flags, HERE / "cosim/client.cpp", *RUNTIME_SOURCES]
    run([args.cxx, *build, "-o", output / "client-native"], logs / "native-build.log")
    clients = {"native": [output / "client-native"]}
    if not args.native_only:
        run([args.aarch64_cxx, "-static", *build, "-o", output / "client-aarch64"], logs / "aarch64-build.log")
        require_static_aarch64(output / "client-aarch64")
        clients["aarch64-cortex-a76"] = [args.qemu, "-cpu", "cortex-a76", output / "client-aarch64"]
    selected = args.scenario or SCENARIOS
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.jobs) as pool:
        futures = [pool.submit(scenario_result, server, client, architecture, scenario, args.build_id, output)
                   for architecture, client in clients.items() for scenario in selected]
        results = [future.result() for future in futures]
    for scenario in selected:
        outcomes = [{key: value for key, value in row.items() if key != "architecture"}
                    for row in results if row["scenario"] == scenario]
        if any(outcome != outcomes[0] for outcome in outcomes):
            raise ValueError(f"{scenario}: the native and AArch64 clients behaved differently")
    (output / "proof.json").write_text(json.dumps({"status": "passed", "results": results}, indent=2) + "\n")
    print(json.dumps({"status": "passed", "cases": len(results)}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True, help="a new directory")
    parser.add_argument("--native-only", action="store_true", help="skip the AArch64 client")
    parser.add_argument("--scenario", action="append", choices=SCENARIOS)
    parser.add_argument("--build-id", default="00112233445566778899aabbccddeeff")
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--cxx", default="c++")
    parser.add_argument("--verilator", default="verilator")
    parser.add_argument("--aarch64-cxx", default="aarch64-linux-gnu-g++")
    parser.add_argument("--qemu", default="qemu-aarch64-static")
    args = parser.parse_args()
    if not re.fullmatch("[0-9a-f]{32}", args.build_id) or args.build_id == "0" * 32:
        parser.error("the build ID must be 32 lowercase hexadecimal digits and not zero")
    for tool in [args.cxx, args.verilator] + ([] if args.native_only else [args.aarch64_cxx, args.qemu]):
        if not shutil.which(tool):
            parser.error(f"{tool} is missing" + ("" if args.native_only else " (--native-only needs no AArch64 tools)"))
    execute(args)


if __name__ == "__main__":
    main()
