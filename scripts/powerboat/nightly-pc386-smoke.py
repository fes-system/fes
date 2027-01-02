#!/usr/bin/env python3
"""Boot the pinned FreeDOS disk on the claimed DE10 pc386 package."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tarfile
import time
import tomllib
from types import SimpleNamespace

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import de25_pc386_smoke as pc386


def drives():
    return Path(os.environ.get("FES_PC386_DRIVES", "/home/deano/fes-drives/pc386/by-name"))


def preflight(directory):
    digest, cylinders = pc386.DISKS["pmode"]
    image = directory / "pmode.img"
    with image.open("rb") as stream:
        pc386.require(image.stat().st_size == cylinders * 16 * 63 * 512 and
                      hashlib.file_digest(stream, "sha256").hexdigest() == digest,
                      "pc386 FreeDOS fixture does not match its pinned identity")
    for tool in ("ffmpeg", "tesseract"):
        pc386.require(shutil.which(tool), f"required capture tool missing: {tool}")


def package_contract(package, revision):
    pc386.require(re.fullmatch(r"[a-f0-9]{64}", package.stem), "invalid pc386 package ID")
    with tarfile.open(package, "r:") as archive:
        descriptor = tomllib.loads(archive.extractfile("manifest.toml").read(65536).decode())
    pc386.require(descriptor["core"]["id"] == "fes.pc386" and
                  descriptor["target"]["platform"] == "de10_nano" and
                  descriptor["build"]["revision"] == revision,
                  "pc386 package target or revision differs from the request")


def private_host(env):
    """Point the FogCast client at the run's private host home, as hilcore.py does."""
    home = env["C_HOST_HOME"]
    return dict(HOME=home, XDG_CONFIG_HOME=home + "/.config", XDG_DATA_HOME=home + "/.local/share",
                XDG_CACHE_HOME=home + "/.cache", XDG_RUNTIME_DIR=home + "/.run", TMPDIR=home + "/tmp")


def live_identity(live, target, game, package, expected=None):
    core = live.get("core_package") or {}
    identity = {"session": live.get("id"), "generation": core.get("generation")}
    pc386.require(live.get("state") == "active" and live.get("target") == target and
                  live.get("game_id") == game and core.get("core_id") == "fes.pc386" and
                  core.get("package_id") == package and identity["session"] and
                  type(identity["generation"]) is int and identity["generation"] > 0,
                  "live session is not the requested DE10 pc386 package")
    pc386.require(expected is None or identity == expected, "pc386 session changed during FreeDOS boot")
    return identity


def stop(smoke, target):
    reply = smoke.host.req("/api/v1/session/stop", {"target": target}, timeout=90)
    pc386.require(not reply.get("error"), f"pc386 stop failed: {reply}")
    deadline = time.monotonic() + 90
    while True:
        live = smoke.host.req("/api/v1/session")
        pc386.require(not live.get("error"), f"pc386 stop status failed: {live}")
        if live.get("state") == "idle":
            smoke.launched = False
            return
        pc386.require(time.monotonic() < deadline, "pc386 did not return to idle")
        time.sleep(0.5)


def run(env):
    output = Path(env["C_OUT"])
    output.mkdir(parents=True, exist_ok=True)
    package = Path(env["C_PKG"])
    kit, target, head = env["C_KIT"], env["C_TARGET"], env["C_HEAD"]
    receipt = {"kit": kit, "head": head, "package_id": package.stem,
               "checks": {}, "verdict": "FAIL"}
    smoke = None
    failure = None
    try:
        pc386.require(kit in ("A", "B") and target, "a claimed DE10 kit is required")
        # A native family's package is built at its assembled commit, not at the nightly main.
        package_contract(package, env.get("FES_NIGHTLY_PACKAGE_REVISION", head))
        preflight(drives())
        args = SimpleNamespace(api=env["C_API"], fogcast=env["C_FOGCAST"],
                               package=package, out=output, drives=drives(), video=env["C_VID"])
        smoke = pc386.Smoke(args, receipt)
        installed = smoke.cli("core-install", str(package))
        pc386.require(installed.get("package_id") == package.stem, "installed package identity differs")
        game = smoke.entry("pmode", "freedos")
        smoke.launched = True
        launched = smoke.host.req("/api/v1/session/launch", {"game_id": game, "target": target}, timeout=180)
        identity = live_identity(launched, target, game, package.stem)
        live_identity(smoke.host.req("/api/v1/session"), target, game, package.stem, identity)
        smoke.session = smoke.host.input_session()
        pc386.require(smoke.session, "pc386 HID session unavailable")
        prompt = smoke.wait_for_dos("freedos", timeout=120)
        pc386.require(prompt.get("session") == identity["session"] and
                      prompt.get("generation") == identity["generation"],
                      "FreeDOS capture belongs to a different pc386 session")
        live_identity(smoke.host.req("/api/v1/session"), target, game, package.stem, identity)
        receipt["checks"]["freedos_boot"] = {**identity, "frame": prompt["frame"],
                                              "disk_sha256": pc386.DISKS["pmode"][0]}
    except Exception as error:  # noqa: BLE001 - preserve failure and still stop the session
        failure = f"{type(error).__name__}: {error}"
        print("pc386 FreeDOS check failed:", failure, flush=True)
    finally:
        if smoke is not None and smoke.launched:
            try:
                stop(smoke, target)
                receipt["checks"]["stop"] = {"state": "idle"}
            except Exception as error:  # noqa: BLE001 - the outer kit runner retains a failed restore
                receipt["cleanup_error"] = f"stop: {type(error).__name__}: {error}"
                failure = failure or receipt["cleanup_error"]
        if failure is None:
            receipt["verdict"] = "PASS"
        else:
            receipt["error"] = failure
        (output / "hil-check.json").write_text(json.dumps(receipt, indent=2) + "\n")
        (output / "result.json").write_text(json.dumps(receipt, indent=2) + "\n")
    print(f"DE10 pc386 FreeDOS {receipt['verdict']}", flush=True)
    return 0 if receipt["verdict"] == "PASS" else 1


if __name__ == "__main__":
    if sys.argv[1:] == ["--preflight"]:
        preflight(drives())
    elif len(sys.argv) == 1:
        os.environ.update(private_host(os.environ))
        sys.exit(run(os.environ))
    else:
        sys.exit("usage: nightly-pc386-smoke.py [--preflight]")
