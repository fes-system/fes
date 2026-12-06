#!/usr/bin/env python3
"""Capture three private DOS Screamer race samples with QEMU and screamer_trace.c.

Supply the retained retail disk (bea5fe8a...), the five 32x20 RGB navigation
templates and QEMU 10's headers/binaries. This writes a fresh output directory.
"""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import time

DISK = "bea5fe8ab95301790ff72bdd57100715e40e78e692ac41a13b06f87ae52dbf8a"
TEMPLATES = {
    "menu": "aa8d9e60a486d6ea761414d50cd69e9e937a428fcefcac8fad16917283cf2de3",
    "name": "824008958ad8cc7f992262dbcaecddc55da252552e8b08b910976b51fce6eb24",
    "track": "ac9bd15017f3a6e89c11a972c1d506a40b7dd33737a6236a0eaa20bf3eaed3df",
    "car": "69e19fbbf68dfb68da43c417b165290a624e0217ee4f55bd040514875cfcd48e",
    "load": "3f49b1bf44a08131c5e09a511c200f46a2a23e0cdce86e267d03b7eb238cfd99",
}


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def sample_ppm(path):
    magic, shape, depth, pixels = path.read_bytes().split(b"\n", 3)
    w, h = map(int, shape.split())
    if magic != b"P6" or depth != b"255" or len(pixels) != w*h*3:
        raise RuntimeError("invalid QEMU screendump")
    sample = bytearray()
    for y in range(20):
        for x in range(32):
            offset = 3*(((2*y+1)*h//40)*w + (2*x+1)*w//64)
            sample.extend(pixels[offset:offset+3])
    return sample


def distance(image, template):
    brightness = sum(image)
    if brightness < len(image)*12:
        return 999
    gain = sum(template) / brightness
    if not 0.35 < gain < 2:
        return 999
    return sum(abs(i*gain - t) for i, t in zip(image, template)) / len(image)


def complete(trace):
    if not trace.exists() or trace.stat().st_size < 100:
        return False
    with trace.open("rb") as stream:
        stream.seek(-100, 2)
        return b"\nEND 3 " in stream.read()


def drive(proc, output, templates, trace):
    def receive():
        line = proc.stdout.readline()
        if not line:
            raise RuntimeError("QEMU closed the monitor")
        return json.loads(line)

    def command(name, arguments=None):
        body = {"execute": name, "arguments": arguments or {}}
        proc.stdin.write(json.dumps(body) + "\n")
        proc.stdin.flush()
        while True:
            reply = receive()
            if "return" in reply:
                return reply["return"]
            if "error" in reply:
                raise RuntimeError(reply["error"])

    def key(name):
        command("human-monitor-command", {"command-line": f"sendkey {name} 140"})

    pages = list(TEMPLATES)
    stage = -1
    last_key = stable_since = retry = 0
    retries = 0
    deadline = time.monotonic() + 1800
    events = []
    screenshot = output / "view.ppm"
    receive()
    command("qmp_capabilities")
    try:
        while not complete(trace):
            now = time.monotonic()
            if now >= deadline:
                raise TimeoutError(f"Screamer did not complete the three samples, stage {stage}")
            time.sleep(0.15 if stage < len(pages) else 0.7)
            if stage == len(pages) or now-last_key < 1:
                continue
            command("screendump", {"filename": str(screenshot)})
            image = sample_ppm(screenshot)
            if stage == -1:
                colorful = sum(max(image[i:i+3])-min(image[i:i+3]) > 50 for i in range(0, len(image), 3))
                if max(image) > 200 and sum(image)/len(image) > 25 and colorful >= 95:
                    key("esc")
                    last_key = now
                    stage = 0
                continue
            name = pages[stage]
            err = distance(image, templates[name])
            if err >= 16.5:
                stable_since = 0
                if stage and now-last_key > 3 and now-retry > 3 and distance(image, templates[pages[stage-1]]) < 15:
                    if retries >= 3:
                        raise RuntimeError(f"menu {pages[stage-1]} did not advance")
                    key("ret")
                    retries += 1
                    retry = now
                if stage == 0 and now-last_key > 9 and now-retry > 10:
                    warm = sum(image[i]>190 and image[i]>2*image[i+1] for i in range(0, 32*3*4, 3))
                    blue = sum(image[i+2]>50 and image[i+2]>1.4*image[i] for i in range(32*3*7, len(image), 3))
                    if warm >= 12 and blue < 230:
                        key("ret")
                        retry = now
                continue
            if not stable_since:
                stable_since = now
            if now-stable_since < 0.85:
                continue
            shutil.copyfile(screenshot, output / f"{name}.ppm")
            if name == "load":
                command("input-send-event", {"events": [{"type": "key", "data": {
                    "down": True, "key": {"type": "qcode", "data": "up"}}}]})
            else:
                key("ret")
            events.append({"page": name, "distance": err})
            (output / "navigation.json").write_text(json.dumps(events, indent=2) + "\n")
            print("Screamer", name, flush=True)
            last_key, stable_since, retries = now, 0, 0
            stage += 1
        if stage != len(pages):
            raise RuntimeError("HUD trace appeared before navigation reached the race")
    finally:
        if proc.poll() is None:
            command("quit")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("disk", "templates", "qemu", "bios", "vgabios", "header-dir", "out"):
        parser.add_argument("--" + name, required=True, type=Path)
    args = parser.parse_args()
    if digest(args.disk) != DISK:
        parser.error("retail disk identity mismatch")
    templates = {}
    for name, sha in TEMPLATES.items():
        path = args.templates / f"{name}.rgb"
        if digest(path) != sha:
            parser.error(f"unexpected navigation image {name}")
        templates[name] = path.read_bytes()
    root = args.out.resolve()
    root.mkdir(exist_ok=False)
    inputs = {k: digest(v) for k, v in (("disk", args.disk), ("qemu", args.qemu), ("bios", args.bios),
              ("vgabios", args.vgabios), ("plugin_header", args.header_dir/"qemu-plugin.h"))}
    source = Path(__file__).with_name("screamer_trace.c")
    inputs["plugin_source"] = digest(source)
    (root/"inputs.json").write_text(json.dumps(inputs, indent=2) + "\n")
    plugin = root/"trace.so"
    cflags = subprocess.check_output(["pkg-config", "--cflags", "glib-2.0"], text=True).split()
    subprocess.run(["cc", "-O2", "-fPIC", "-shared", *cflags, "-I", args.header_dir,
                    source, "-o", plugin], check=True)
    disk = root/"disk.img"
    shutil.copyfile(args.disk, disk)
    mimage = str(disk) + "@@32256"
    auto = subprocess.check_output(["mtype", "-b", "-i", mimage, "::AUTOEXEC.BAT"]).rstrip(b"\r\n\x1a")
    batch = root/"AUTOEXEC.BAT"
    batch.write_bytes(auto+b"\r\nCALL C:\\RACE.BAT\r\n")
    subprocess.run(["mcopy", "-o", "-i", mimage, batch, "::AUTOEXEC.BAT"], check=True)
    trace = root/"instructions.txt"
    argv = [str(args.qemu), "-machine", "pc", "-accel", "tcg,one-insn-per-tb=on", "-cpu", "pentium",
            "-m", "16", "-nodefaults", "-no-reboot", "-nic", "none", "-display", "none", "-qmp", "stdio",
            "-bios", str(args.bios), "-device", f"VGA,romfile={args.vgabios}", "-audiodev", "none,id=none",
            "-device", "sb16,audiodev=none", "-drive", f"file={disk},format=raw,if=ide,index=0",
            "-rtc", "base=1996-01-01T12:00:00,clock=vm", "-boot", "c", "-icount", "shift=5,sleep=off",
            "-plugin", f"{plugin},out={trace}"]
    (root/"command.json").write_text(json.dumps(argv, indent=2) + "\n")
    with (root/"qemu.stderr").open("w") as stderr:
        proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=stderr, text=True)
        try:
            drive(proc, root, templates, trace)
        finally:
            if proc.poll() is None:
                try:
                    proc.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
        if proc.returncode:
            raise RuntimeError(f"QEMU exit {proc.returncode}")


if __name__ == "__main__":
    main()
