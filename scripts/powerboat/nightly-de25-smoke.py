#!/usr/bin/env python3
"""Record software under a DE25 kit claim and apply registered nightly checks."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys


out = Path(os.environ["C_OUT"])
kit = os.environ.get("C_KIT")
if not isinstance(kit, str) or not re.fullmatch(r"[A-Z0-9]{2,12}", kit) or kit in ("A", "B"):
    raise SystemExit(f"DE25 nightly adapter requires a DE25 kit short name, got {kit!r}")

# Match the DE10 receipt: capture both installed software and the binaries
# currently running under the claim. The DE25 runner has already installed and
# activated the exact-head software bundle before it starts package smoke.
probe = r"""
set -e
cd /usr/sbin
for name in fes-kit-data fes-kit-software fogcast-kit fogcast-tenfoot mister-agent mister-runtime; do
    sha256sum "$name"
done
for name in fogcast-tenfoot mister-runtime; do
    set -- $(pidof "$name")
    [ "$#" -eq 1 ]
    sha256sum "/proc/$1/exe" | sed "s| .*| active-$name|"
done
tr '\000' '\n' < "/proc/$(pidof mister-runtime)/cmdline" | tail -n 3
"""
software = subprocess.run([Path.home() / "lander-hilq/kits/kssh", kit, probe],
                          capture_output=True)
if software.returncode:
    sys.stderr.buffer.write(software.stderr)
    raise SystemExit("could not record software running under the DE25 kit claim")
(out / "release-software.txt").write_bytes(software.stdout)

if not os.environ.get("FES_NIGHTLY_CORE"):
    raise SystemExit("FES_NIGHTLY_CORE is required")
if os.environ["FES_NIGHTLY_CORE"] == "fes.menu":
    # The DE25 runner loads the candidate as a volatile package. The runner has already
    # verified its archive, exact active package, HDMI transitions and Stop.
    package = Path(os.environ["C_PKG"])
    result = json.loads((out / "menu-result.json").read_bytes())
    if (result["verdict"], result["kit"], result["head"], result["core_id"],
            result["package_id"], result["package"]) != (
            "PASS", kit, os.environ["C_HEAD"], "fes.menu", package.stem, str(package)):
        raise SystemExit("DE25 MENU lifecycle evidence does not match the candidate")
    with package.open("rb") as stream:
        archive_sha256 = hashlib.file_digest(stream, "sha256").hexdigest()
    if archive_sha256 != os.environ["C_PKG_SHA256"]:
        raise SystemExit("DE25 MENU archive differs from the verified package")
    result["archive_sha256"] = archive_sha256
    (out / "menu-result.json").write_text(json.dumps(result, sort_keys=True) + "\n")
checker = os.environ.get("FES_NIGHTLY_CHECKER")
if checker:
    frames = sorted((out / "fr").glob("05-boot-*.png"))
    frames.extend(out / "fr" / name for name in ("10-core.png", "11-core.png"))
    subprocess.run([sys.executable, checker, "--output", out / "hil-check.json", *frames], check=True)
if os.environ["FES_NIGHTLY_CORE"] == "fes.pcxt-dos":
    # The core smoke has already read the boot prompt off the unscaled frame API.
    program = Path(__file__).resolve().with_name("nightly-pcxt-dos-smoke.py")
    video = os.environ["C_API"] + "/api/v1/session/frame?source=raw&format=png"
    subprocess.run([sys.executable, program, "result.json"], env=dict(os.environ, C_VID=video), check=True)
