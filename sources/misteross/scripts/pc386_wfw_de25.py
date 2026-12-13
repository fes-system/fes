#!/usr/bin/env python3
"""Check the companion BIOS on CBL inside an existing managed-kit claim.

The caller supplies the admitted package, the claim owner and the isolated
FogCast target config. Frames and DOS files are private run evidence.
"""
from pathlib import Path
import argparse
import re
import subprocess
import sys
import tarfile
import tomllib
import time
import signal

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts import pc386_wfw_kit_acceptance as acceptance


def text(picture, *, desktop=False):
    frame = acceptance.wfw.picture(picture) if desktop else picture
    header = f"P6\n{frame.width} {frame.height}\n255\n".encode()
    ppm = header + frame.rgb
    if desktop:
        ppm = subprocess.check_output(
            ["ffmpeg", "-v", "error", "-i", "-", "-vf", "scale=iw*3:ih*3:flags=neighbor",
             "-f", "image2pipe", "-c:v", "ppm", "-"], input=ppm, timeout=15)
    capture = subprocess.run(
        ["tesseract", "stdin", "stdout", "--psm", "11"],
        input=ppm, capture_output=True, check=True, timeout=15)
    return capture.stdout.decode(errors="replace").lower()


def active_disk_mode(capture_text):
    """Use only the Disk Access field. The File Access field is independent."""
    disk_access = re.search(r"\bdisk access\s*:?(.*?)(?:\bfile access\b|\Z)", capture_text, re.S)
    if disk_access:
        value = disk_access.group(1).lstrip()[:40]
        if re.search(r"\busing bios\b", value):
            return "BIOS"
        if re.search(r"\b32\s*[-– ]?\s*bit\b", value):
            return "32-bit"
    return "unknown"


class CBLRun(acceptance.Run):
    def boot_dos(self):
        self.load(self.game, self.image, self.record)
        # Deliver Delete as soon as the package opens its input stream.
        remote = self.input()
        remote._frame(1, device=0, event_kind=0, action=1, code=0x104c)
        time.sleep(0.10)
        remote._frame(1, device=0, event_kind=0, action=0, code=0x104c)
        frame, _ = self.wait_for(
            "post-or-setup", lambda frame: "cmos setup" in text(frame), 10)
        setup = frame is not None
        self.result["setup_over_hdmi"] = setup
        if setup:
            remote.tap("esc")
        frame, _ = self.wait_for(
            "msdos-prompt",
            lambda frame: acceptance.wfw.text_screen(frame, profile=self.capture_profile)["found"], 50)
        if frame is None:
            raise acceptance.AcceptanceError("MS-DOS prompt was not visible")
        time.sleep(5)
        self.save()

    def disk_access(self):
        # The Virtual Memory dialog reports the active path. Keep its settings.
        remote = self.input()
        self.run_command("control")
        frame, _ = self.wait_for(
            "control-panel",
            lambda frame: bool(re.search(r"control.{0,4}panel|desktop.*enhanced|enhanced.*desktop",
                                         text(frame, desktop=True).replace("\n", " "))), 30)
        mode = "unknown"
        if frame is not None:
            remote.tap("e")
            remote.tap("enter")
            frame, _ = self.wait_for(
                "enhanced", lambda frame: bool(re.search(r"virtual memory|unable to initialize ports",
                                                         text(frame, desktop=True))), 25)
            if frame is not None and "unable to initialize ports" in text(frame, desktop=True):
                remote.tap("enter")
                time.sleep(2)
            remote.tap("v", ("lalt",))
            frame, _ = self.wait_for(
                "virtual-memory", lambda frame: bool(re.search(r"disk status|disk access",
                                                               text(frame, desktop=True))), 25)
            if frame is not None:
                mode = active_disk_mode(text(frame, desktop=True))
        self.result["windows_disk_access"] = mode
        self.save()

    def exit_windows(self):
        super().exit_windows()
        self.stop()
        self.load(self.game, self.image, self.record)
        frame, _ = self.wait_for(
            "relaunch-prompt",
            lambda frame: acceptance.wfw.text_screen(frame, profile=self.capture_profile)["found"], 60)
        if frame is None:
            raise acceptance.AcceptanceError("MS-DOS did not return after Stop and relaunch")
        for label in ("dos", "note"):
            self.input().type(f"type c:\\wfw{label}.txt\n")
            frame, _ = self.wait_for(
                "relaunch-" + label, lambda frame: f"feswfw {label} {self.nonce.lower()}" in text(frame), 30)
            self.result.setdefault("relaunch", {})[label] = frame is not None
        self.save()
        # Check disk mode on a second Windows launch after both files have
        # survived Stop. A dialog or an OCR failure cannot prevent this
        # run's persistence evidence from being collected.
        self.input().type("win\n")
        frame, _ = self.wait_for(
            "relaunch-manager",
            lambda frame: acceptance.wfw.program_manager(frame, profile=self.capture_profile)["found"], 60)
        if frame is not None:
            self.disk_access()


def interrupted(*_):
    raise acceptance.AcceptanceError("SIGTERM")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--owner", required=True)
    parser.add_argument("--kit-ssh", type=Path, required=True)
    args = parser.parse_args()
    with tarfile.open(args.package, "r:*") as archive:
        manifest = tomllib.loads(archive.extractfile("manifest.toml").read().decode())
    core = manifest["core"]["id"]
    if core not in ("fes.pc386", "fes.pcp5") or manifest["target"]["platform"] != "de25_nano":
        parser.error("expected a sealed DE25 PC package")
    if args.out.exists() and any(args.out.iterdir()):
        parser.error("the private evidence directory must be empty")
    acceptance.CORE = core
    args.kit = "D25"
    args.target = "de25"
    args.video = acceptance.KITS["D25"]["video"]
    args.capture_profile = "ms2109"
    args.status_file = Path.home() / "kit-status/de25-TRWU8CBL-STATUS.md"
    args.drive = "wfw-msdos"
    args.scrub = None
    signal.signal(signal.SIGTERM, interrupted)
    run = CBLRun(args)
    code = run.main()
    checks = {
        "setup_over_hdmi": run.result.get("setup_over_hdmi") is True,
        "windows_32_bit_disk_access": run.result.get("windows_disk_access") == "32-bit",
        "files_visible_after_relaunch": run.result.get("relaunch") == {"dos": True, "note": True},
    }
    run.result["companion_bios_checks"] = checks
    run.result["companion_bios_pass"] = code == 0 and all(checks.values())
    run.save()
    print("Companion BIOS checks", checks, flush=True)
    return 0 if run.result["companion_bios_pass"] else 1


if __name__ == "__main__":
    sys.exit(main())
