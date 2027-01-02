#!/usr/bin/env python3
"""Run a DOS program on the claimed PC/XT package and see it return to DOS.

nightly-de10-smoke.py and nightly-de25-smoke.py start this after the ordinary
core smoke and the boot prompt check, and name the JSON file in the run's
output that its result joins. It boots the pinned FESCOM floppy, types the
program's name, presses the key the program waits for and reads its result off
the picture: HDMI on a DE10, the unscaled frame API on a DE25. The floppy is
built here and must match its pinned SHA-256.
"""
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import de25_conformance as conformance
import pcxt_dos_hil_acceptance as visual

FLOPPY_SHA256 = "ad4783e8b4decc6859df9389d374cb60ba55b735a0694901e48e02038aa67480"
READY, PASS, FAIL = "FES COM READY (PRESS K)", "FES COM PASS", "FES COM FAIL"
BOOT_SECONDS, PROGRAM_SECONDS, STOP_SECONDS = 120, 40, 90


def require(value, message):
    if not value:
        raise RuntimeError(message)


def use_private_host(env):
    """Point the FogCast client at the run's private host home, as hilcore.py does."""
    home = env.get("C_HOST_HOME")
    if home:
        env.update(HOME=home, XDG_CONFIG_HOME=home + "/.config", XDG_DATA_HOME=home + "/.local/share",
                   XDG_CACHE_HOME=home + "/.cache", XDG_RUNTIME_DIR=home + "/.run", TMPDIR=home + "/tmp")


def build_floppy(output):
    subprocess.run([sys.executable, "scripts/pcxt_acceptance_media.py", "com", "--output", output],
                   cwd=visual.CORE_TREE / "sources/misteross", check=True, timeout=60, stdout=subprocess.DEVNULL)
    return output


def program_result(lines):
    """What the program has printed so far: "", "ready" or "pass"."""
    def row(marker, start=0):
        return next((index for index in range(start, len(lines)) if marker in lines[index]), None)

    require(row(FAIL) is None, "the DOS program reported a failure")
    ready = row(READY)
    if ready is None:
        return ""
    passed = row(PASS, ready)
    if passed is None or row("A:\\>", passed) is None:
        return "ready"
    return "pass"


class Check:
    def __init__(self, env):
        self.out = Path(env["C_OUT"]) / "program"
        self.out.mkdir(parents=True, exist_ok=True)
        self.package = Path(env["C_PKG"])
        self.target, self.video = env["C_TARGET"], env["C_VID"]
        self.host = conformance.Host(env["C_API"], env["C_FOGCAST"], self.out)
        self.font = visual.load_font()
        self.frames = 0

    def cli(self, *args):
        code, value, output = self.host.cli(*args)
        require(code == 0, f"{args[0]} failed: {output[:300]}")
        return value

    def capture(self):
        self.frames += 1
        path = self.out / f"{self.frames:02d}.png"
        require(conformance.grab(self.video, path), "HDMI capture failed")
        return path.name, visual.decode_capture(path)[:3]

    def wait(self, what, seconds, read):
        deadline = time.monotonic() + seconds
        while True:
            name, frame = self.capture()
            found = read(frame)
            if found:
                return name, found
            require(time.monotonic() < deadline, f"{what} did not appear, last frame {name}")
            time.sleep(1)

    def prompt(self, frame):
        try:
            return visual.find_prompt(*frame, self.font)
        except visual.PromptMissing:
            return None

    def session(self, game, identity=None):
        """The live session, which must still be the one this check launched."""
        live = self.host.req("/api/v1/session")
        core = live.get("core_package") or {}
        found = {"session": live.get("id"), "generation": core.get("generation")}
        require(live.get("state") == "active" and live.get("game_id") == game and
                core.get("package_id") == self.package.stem and found["session"] and found["generation"],
                "the live session is not the requested PC/XT package")
        require(identity in (None, found), "the PC/XT session changed during the check")
        return found

    def keys(self, *tokens):
        for token in tokens:
            reply = self.host.tap(self.input, token)
            require(reply.get("ok") is True, f"key {token} was not accepted: {reply}")
            time.sleep(0.15)

    def run(self):
        floppy = build_floppy(self.out / "fescom.img")
        installed = self.cli("core-install", str(self.package))
        require(installed.get("package_id") == self.package.stem, "installed package identity differs")
        media = self.cli("core-media-install", str(floppy))
        require(media.get("media_id") == FLOPPY_SHA256, "the imported floppy differs from its pinned SHA-256")
        game = self.cli("core-entry", f"PC/XT DOS program {secrets.token_hex(6)}",
                        self.package.stem, "disk", FLOPPY_SHA256)["game_id"]
        try:
            launched = self.host.req("/api/v1/session/launch", {"game_id": game, "target": self.target}, timeout=180)
            require(launched.get("state") == "active", f"launch failed: {launched}")
            identity = self.session(game)
            self.input = self.host.input_session()
            require(self.input, "the PC/XT keyboard session is unavailable")
            boot, anchor = self.wait("the DOS prompt", BOOT_SECONDS, self.prompt)

            def printed(result):
                return lambda frame: program_result(
                    visual.read_anchored(frame, self.font, anchor, frame[:2])) == result

            self.keys(*"fescom", "enter")
            ready, _ = self.wait("the program's first line", PROGRAM_SECONDS, printed("ready"))
            self.keys("k")
            passed, _ = self.wait("the program's result and the DOS prompt", PROGRAM_SECONDS, printed("pass"))
            self.session(game, identity)
        finally:
            self.stop()
        return {**identity, "floppy_sha256": FLOPPY_SHA256,
                "frames": {"boot": boot, "ready": ready, "pass": passed}}

    def stop(self):
        reply = self.host.req("/api/v1/session/stop", {"target": self.target}, timeout=90)
        require(not reply.get("error"), f"stop failed: {reply}")
        deadline = time.monotonic() + STOP_SECONDS
        while self.host.req("/api/v1/session").get("state") != "idle":
            require(time.monotonic() < deadline, "the PC/XT session did not return to idle")
            time.sleep(0.5)


def main():
    use_private_host(os.environ)
    receipt = {"verdict": "FAIL", "package_id": Path(os.environ["C_PKG"]).stem}
    try:
        receipt.update(Check(os.environ).run(), verdict="PASS")
    except Exception as error:  # noqa: BLE001 - every failure belongs in the receipt
        receipt["error"] = f"{type(error).__name__}: {error}"
    output = Path(os.environ["C_OUT"]) / sys.argv[1]
    output.write_text(json.dumps({**json.loads(output.read_text()), "dos_program": receipt}, indent=2) + "\n")
    print("PC/XT DOS program", receipt["verdict"], receipt.get("error", ""), flush=True)
    return 0 if receipt["verdict"] == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main())
