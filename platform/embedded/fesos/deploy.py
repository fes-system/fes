#!/usr/bin/env python3
"""Hot-deploy a dual-boot FesOS FIT image (u-boot.itb -> FES/UPLOAD.BIN) over HTTP."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import struct
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[3]
MAX_FIT_BYTES = 16 << 20
FDT_MAGIC = 0xD00DFEED
FDT_HEADER_BYTES = 40
FDT_BEGIN_NODE = 1


def validate_fit_bytes(data: bytes) -> None:
    """Validate that data has a bounded big-endian FDT header matching storagepolicy."""
    if len(data) < FDT_HEADER_BYTES or len(data) > MAX_FIT_BYTES:
        raise ValueError(f"FIT image size {len(data)} out of range [{FDT_HEADER_BYTES}, {MAX_FIT_BYTES}]")
    magic, totalsize, off_struct, off_strings, _, version, last_comp, _, size_strings, size_struct = struct.unpack(
        ">10I", data[:FDT_HEADER_BYTES]
    )
    if magic != FDT_MAGIC:
        raise ValueError(f"bad FIT magic {magic:#x} (want {FDT_MAGIC:#x})")
    if totalsize < FDT_HEADER_BYTES or totalsize > len(data):
        raise ValueError(f"invalid FIT totalsize {totalsize} for {len(data)}-byte image")
    if version < 16 or last_comp > version:
        raise ValueError(f"unsupported FDT version {version} (last_comp={last_comp})")
    if off_struct < FDT_HEADER_BYTES or off_struct >= totalsize or off_struct % 4 != 0:
        raise ValueError(f"invalid FDT struct offset {off_struct}")
    if off_strings < FDT_HEADER_BYTES or off_strings > totalsize:
        raise ValueError(f"invalid FDT strings offset {off_strings}")
    if off_struct + size_struct > totalsize or off_strings + size_strings > totalsize:
        raise ValueError("FDT struct/strings block exceeds totalsize")
    if off_struct + 4 > totalsize:
        raise ValueError("FDT struct block too small for root node")
    tok = struct.unpack(">I", data[off_struct : off_struct + 4])[0]
    if tok != FDT_BEGIN_NODE:
        raise ValueError(f"expected FDT_BEGIN_NODE ({FDT_BEGIN_NODE}), got {tok}")


def _http_opener() -> urllib.request.OpenerDirector:
    return urllib.request.build_opener(urllib.request.ProxyHandler({}))


def _http_request(
    opener: urllib.request.OpenerDirector,
    url: str,
    token: str,
    *,
    method: str = "GET",
    body: bytes | None = None,
    headers: dict[str, str] | None = None,
    timeout: float = 30.0,
) -> tuple[int, dict[str, str], bytes]:
    hdrs = {}
    if token:
        hdrs["Authorization"] = f"Bearer {token}"
    if headers:
        hdrs.update(headers)
    req = urllib.request.Request(url, data=body, headers=hdrs, method=method)
    try:
        with opener.open(req, timeout=timeout) as resp:
            return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, {k.lower(): v for k, v in exc.headers.items()}, exc.read()


def _resolve_token(args: argparse.Namespace) -> str:
    if args.token:
        return args.token.strip()
    if args.token_file:
        text = Path(args.token_file).read_text(encoding="utf-8").strip()
        if text.startswith("{"):
            return str(json.loads(text)["token"]).strip()
        return text
    return os.environ.get("FES_AGENT_TOKEN", "").strip()


def build_fpgaload_command(args: argparse.Namespace, out_dir: Path) -> list[str]:
    """Assemble the run.py fpgaload command line for DE25 FIT image builds."""
    go_bin = Path(args.compiler).resolve()
    mod_cache = Path(args.module_cache).resolve()
    projects = Path(args.projects_dir).resolve()
    inputs = Path(args.inputs_dir).resolve()
    usb_input = args.usb_input or ("multi" if args.parity_profile else "uart-only")

    fpgaload_cmd = [
        sys.executable,
        "-u",
        str(ROOT / "platform/embedded/fesos/run.py"),
        "fpgaload",
        "--board",
        "de25-nano",
        "--compiler",
        str(go_bin),
        "--module-cache",
        str(mod_cache),
        "--profile",
        str(ROOT / "platform/embedded/nano/sd-profile.json"),
        "--hps-first-project",
        str(projects / "computer-project"),
        "--menu-project",
        str(projects / "menu-project"),
        "--firmware-rom",
        str(inputs / "ZX81.ROM"),
        "--rom-host-go",
        str(go_bin),
        "--agent-controllable",
        "--output",
        str(out_dir / "fpgaload"),
    ]
    if args.hostname:
        fpgaload_cmd.extend(["--network-dhcp-hostname", args.hostname])
    if usb_input == "uart-only":
        fpgaload_cmd.append("--tenfoot-uart-only")
    if args.parity_profile:
        fpgaload_cmd.extend(
            [
                "--de25-parity-profile",
                "--initial-tape",
                "--retain-configuration",
                "--paired-ethernet",
                "--network-dhcp",
            ]
        )
        if usb_input in ("boot-keyboard", "gamepad"):
            fpgaload_cmd.extend(["--shared-usb-input", usb_input])
    else:
        shared_usb = usb_input if usb_input != "uart-only" else "boot-keyboard"
        fpgaload_cmd.extend(
            [
                "--shared-usb-input",
                shared_usb,
                "--shared-core-shell",
                "--de25-standard-cores",
                "--initial-tape",
                "--retain-configuration",
                "--appliance-writable-storage",
                "--sd-transfer-clock",
                "25000000",
                "--computer-control",
                "--computer-reload",
                "--computer-storage-return",
                "--selected-programs",
                "--tenfoot-serial",
                "--paired-ethernet",
                "--network-dhcp",
            ]
        )
    if args.panic_reboot:
        fpgaload_cmd.append("--panic-reboot")
    if args.fesdata3_writable:
        fpgaload_cmd.append("--fesdata3-writable")
    if args.pr_shell:
        fpgaload_cmd.extend(["--pr-shell", "--sd-shared"])
    if args.watchdog_timeout > 0:
        fpgaload_cmd.extend(["--watchdog-timeout", str(args.watchdog_timeout)])
    if args.watchdog_clock_hz > 0:
        fpgaload_cmd.extend(["--watchdog-clock-hz", str(args.watchdog_clock_hz)])
    return fpgaload_cmd


def build_bl31_nano_flags(args: argparse.Namespace) -> list[str]:
    flags = [
        "--nano-firmware-ocram",
        "--nano-firmware-mmu",
        "--nano-capability-observe",
        "--nano-sdm-input-transfer",
        "--nano-sdm-source-rearm",
        "--nano-jitter",
        "seed",
        "--nano-mac-handoff",
        "--nano-mac-table-trial",
        "--nano-mac-coexistence-trial",
        "--nano-mac-menu-supplier",
        "--nano-worker-cpus",
    ]
    if args.pr_shell or args.parity_profile:
        flags.extend(["--nano-pr-shell", "--nano-shared-sd"])
    return flags


def _build_artifact(args: argparse.Namespace) -> Path:
    out_dir = Path(args.output).resolve()
    if out_dir.exists():
        shutil.rmtree(out_dir)
    out_dir.mkdir(parents=True)

    cards_root = Path(args.tools_root).resolve()
    tools = cards_root / "tools/tools"
    cross = str(tools / "uboot-bin/aarch64-linux-gnu-")

    env = dict(os.environ)
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    env["FES_EXPERIMENTAL_DE25_EMBEDDED"] = "1"
    env["PATH"] = f"{tools}/root/usr/bin:{tools}/bin:/usr/sbin:/sbin:{env.get('PATH', '')}"
    ld = env.get("LD_LIBRARY_PATH", "")
    env["LD_LIBRARY_PATH"] = f"{tools}/root/usr/lib/x86_64-linux-gnu" + (f":{ld}" if ld else "")
    py = env.get("PYTHONPATH", "")
    env["PYTHONPATH"] = f"{tools}/python" + (f":{py}" if py else "")
    env["SWIG_LIB"] = f"{tools}/root/usr/share/swig/4.3.0"
    env["GOFLAGS"] = "-buildvcs=false"

    fpgaload_cmd = build_fpgaload_command(args, out_dir)

    subprocess.run(fpgaload_cmd, cwd=ROOT, env=env, check=True)
    subprocess.run(
        [
            sys.executable,
            "-u",
            str(ROOT / "platform/embedded/entry/build.py"),
            "--target",
            "de25-nano",
            "--payload",
            str(out_dir / "fpgaload/fpgaload.elf"),
            "--nano-build",
            str(out_dir / "fpgaload"),
            "--profile",
            str(ROOT / "platform/embedded/nano/sd-profile.json"),
            "--image-address",
            "0x96080000",
            "--cross-prefix",
            cross,
            "--output",
            str(out_dir / "fesos-entry"),
        ],
        cwd=ROOT,
        env=env,
        check=True,
    )
    nano_flags = build_bl31_nano_flags(args)
    subprocess.run(
        [
            sys.executable,
            "-u",
            str(ROOT / "platform/embedded/firmware/build_terasic.py"),
            "--reference-repo",
            str(cards_root / "tools/vendor/terasic-tfa-git"),
            "--cross-prefix",
            cross,
            "--output",
            str(out_dir / "fesos-bl31"),
            "--jobs",
            str(args.jobs),
            "--nano-owned-bridges",
            "--nano-cold-serial-entry",
            str(out_dir / "fesos-entry"),
            *nano_flags,
        ],
        cwd=ROOT,
        env=env,
        check=True,
    )
    subprocess.run(
        [
            sys.executable,
            "-u",
            str(ROOT / "platform/embedded/firmware/build_terasic_uboot.py"),
            "--reference-repo",
            str(cards_root / "tools/vendor/terasic-uboot-git"),
            "--bl31-build",
            str(out_dir / "fesos-bl31"),
            "--cross-prefix",
            cross,
            "--output",
            str(out_dir / "fesos-uboot"),
            "--jobs",
            str(args.jobs),
            "--native-entry-build",
            str(out_dir / "fesos-entry"),
            "--native-autoboot",
            *nano_flags,
        ],
        cwd=ROOT,
        env=env,
        check=True,
    )
    return out_dir / "fesos-uboot/build/u-boot.itb"


def deploy(args: argparse.Namespace) -> dict:
    started = time.monotonic()
    target = args.target.rstrip("/")
    token = _resolve_token(args)
    if not token and not args.allow_unauthenticated:
        raise RuntimeError("bearer token required (--token, --token-file, or FES_AGENT_TOKEN)")

    if args.artifact:
        artifact = Path(args.artifact).resolve()
    elif args.build:
        artifact = _build_artifact(args)
    else:
        raise RuntimeError("either --artifact or --build must be specified")

    payload = artifact.read_bytes()
    validate_fit_bytes(payload)
    digest = hashlib.sha256(payload).hexdigest()

    opener = _http_opener()
    before_boot_id = ""
    if args.wait_ready and not args.no_reboot:
        st, _, raw = _http_request(opener, f"{target}/v1/health", token, timeout=10.0)
        if st == 200:
            try:
                before_boot_id = str(json.loads(raw).get("boot_id", "") or "")
            except ValueError:
                before_boot_id = ""

    lease_token = ""
    claim_body = json.dumps({
        "request_id": secrets.token_hex(32),
        "owner": "fesos-deploy",
        "purpose": "boot-upload",
    }).encode()
    cst, _, craw = _http_request(
        opener,
        f"{target}/v1/kit/claim",
        token,
        method="POST",
        body=claim_body,
        headers={"Content-Type": "application/json"},
        timeout=15.0,
    )
    if cst != 200:
        raise RuntimeError(f"POST /v1/kit/claim failed HTTP {cst}: {craw.decode(errors='replace')[:400]}")
    lease_token = str(json.loads(craw).get("token", "") or "")
    if not lease_token:
        raise RuntimeError("POST /v1/kit/claim returned no lease token")

    renew_stop = threading.Event()

    def _renew_loop() -> None:
        while not renew_stop.wait(20.0):
            try:
                _http_request(
                    opener,
                    f"{target}/v1/kit/renew",
                    token,
                    method="POST",
                    headers={"X-FogCast-Kit-Lease": lease_token},
                    timeout=10.0,
                )
            except Exception:  # noqa: BLE001
                return

    renew_thread = threading.Thread(target=_renew_loop, daemon=True)
    renew_thread.start()

    def _stop_renew() -> None:
        renew_stop.set()
        renew_thread.join(timeout=2.0)

    def _release_lease() -> None:
        _stop_renew()
        if not lease_token:
            return
        try:
            _http_request(
                opener,
                f"{target}/v1/kit/release",
                token,
                method="POST",
                headers={"X-FogCast-Kit-Lease": lease_token},
                timeout=10.0,
            )
        except Exception:  # noqa: BLE001
            pass

    reboot_flag = "0" if args.no_reboot else "1"
    up_started = time.monotonic()
    try:
        st, _, raw = _http_request(
            opener,
            f"{target}/v1/boot/upload?reboot={reboot_flag}",
            token,
            method="POST",
            body=payload,
            headers={
                "Content-Type": "application/octet-stream",
                "X-FES-SHA256": digest,
                "X-FES-Reboot": reboot_flag,
                "X-FogCast-Kit-Lease": lease_token,
            },
            timeout=args.upload_timeout,
        )
    except Exception:
        _release_lease()
        raise
    _stop_renew()
    upload_s = time.monotonic() - up_started
    if st != 200:
        _release_lease()
        raise RuntimeError(f"POST /v1/boot/upload failed HTTP {st}: {raw.decode(errors='replace')[:400]}")

    res = json.loads(raw)
    if not res.get("verified") or res.get("sha256") != digest or int(res.get("bytes", -1)) != len(payload):
        _release_lease()
        raise RuntimeError(f"upload verification mismatch: {res}")
    if args.no_reboot:
        _release_lease()

    out: dict = {
        "artifact": str(artifact),
        "bytes": len(payload),
        "sha256": digest,
        "upload": res,
        "upload_seconds": round(upload_s, 3),
    }

    if args.wait_ready and not args.no_reboot:
        rb_started = time.monotonic()
        deadline = rb_started + args.wait_timeout
        after_health = None
        # Brief delay so we do not observe pre-reset /v1/health on fast local/mock targets.
        time.sleep(0.25)
        while time.monotonic() < deadline:
            try:
                hst, _, hraw = _http_request(opener, f"{target}/v1/health", token, timeout=5.0)
                if hst == 200:
                    j = json.loads(hraw)
                    bid = str(j.get("boot_id", "") or "")
                    if j.get("ready") is True and (not before_boot_id or (bid and bid != before_boot_id)):
                        after_health = j
                        break
            except Exception:
                pass
            time.sleep(1.0)
        if after_health is None:
            raise RuntimeError(f"target did not return ready after reboot within {args.wait_timeout}s")

        # BootOSStatus waits for FinalizeStartupTrial to finish SHA-256 verification
        # (and backup promotion after rollback) over PIO SDHCI before responding.
        boot_os_timeout = max(60.0, min(float(args.wait_timeout), 180.0))
        bst, _, braw = _http_request(opener, f"{target}/v1/boot/os", token, timeout=boot_os_timeout)
        if bst != 200:
            raise RuntimeError(f"GET /v1/boot/os after reboot failed HTTP {bst}: {braw.decode(errors='replace')[:200]}")
        boot_os = json.loads(braw)
        out["reboot_seconds"] = round(time.monotonic() - rb_started, 3)
        out["before_boot_id"] = before_boot_id
        out["after_boot_id"] = after_health.get("boot_id", "")
        out["health"] = after_health
        out["boot_os"] = boot_os

        trial = boot_os.get("trial") or {}
        if trial.get("state") == "rolled_back":
            restored = trial.get("restored_sha256", "backup")
            raise RuntimeError(
                f"deployed image {digest} failed trial and automatically rolled back to {restored}"
            )
        if trial.get("state") == "confirmed" and trial.get("sha256") and trial.get("sha256") != digest:
            raise RuntimeError(
                f"confirmed trial sha256 {trial.get('sha256')} != deployed {digest}"
            )

        if args.tail_logs > 0:
            lst, _, lraw = _http_request(
                opener,
                f"{target}/v1/logs?tail={int(args.tail_logs)}&format=text",
                token,
                timeout=30.0,
            )
            if lst != 200:
                raise RuntimeError(f"GET /v1/logs failed HTTP {lst}")
            out["log_tail"] = lraw.decode(errors="replace")

    out["total_seconds"] = round(time.monotonic() - started, 3)
    return out


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--target", required=True, help="Target base URL, e.g. http://192.168.10.3:8182")
    ap.add_argument("--token", default="", help="Bearer token")
    ap.add_argument("--token-file", default="", help="Path to raw token or AGENT.JSN")
    ap.add_argument("--allow-unauthenticated", action="store_true", help="Allow requests without bearer token")
    ap.add_argument("--artifact", default="", help="Path to dual-boot u-boot.itb to upload")
    ap.add_argument("--build", action="store_true", help="Build DE25 u-boot.itb before uploading")
    ap.add_argument("--output", default=str(ROOT / "out/fesos-deploy"), help="Build output dir for --build")
    ap.add_argument("--hostname", default="", help="Optional DHCP hostname override for --build (empty derives fes-de25-<last6mac> at runtime)")
    ap.add_argument("--parity-profile", action="store_true", help="Use --de25-parity-profile when building (includes PR shell and shared SD)")
    ap.add_argument(
        "--usb-input",
        choices=("uart-only", "boot-keyboard", "gamepad", "multi"),
        default="",
        help="USB input mode when building (default: multi with --parity-profile, else uart-only)",
    )
    ap.add_argument("--panic-reboot", action="store_true", help="Enable --panic-reboot when building")
    ap.add_argument("--fesdata3-writable", action="store_true", help="Enable --fesdata3-writable when building")
    ap.add_argument("--pr-shell", action="store_true", help="Enable --pr-shell and --nano-pr-shell when building")
    ap.add_argument("--watchdog-timeout", type=int, default=0, help="DesignWare APB watchdog timeout in seconds [1, 60]")
    ap.add_argument("--watchdog-clock-hz", type=int, default=0, help="Agilex 5 L4 watchdog clock frequency in Hz")
    ap.add_argument("--tools-root", default="/home/deano/fes-hil/clean4/cards", help="DE25 card tools root")
    ap.add_argument(
        "--compiler",
        default=str(ROOT / "out/embedded-base-tools/tamago/usr/local/tamago-go/bin/go"),
        help="Path to tamago-go compiler",
    )
    ap.add_argument("--module-cache", default="/home/deano/go/pkg/mod", help="Go module cache")
    ap.add_argument("--projects-dir", default=str(ROOT / "out/k105-build/projects"), help="DE25 HPS projects dir")
    ap.add_argument("--inputs-dir", default=str(ROOT / "out/k105-build/inputs"), help="DE25 firmware inputs dir")
    ap.add_argument("--jobs", type=int, default=8, help="Parallel build jobs for BL31/U-Boot")
    ap.add_argument("--no-reboot", action="store_true", help="Stage FES/UPLOAD.BIN without triggering reboot")
    ap.add_argument("--wait-ready", action="store_true", help="Poll /v1/health and /v1/boot/os until back online")
    ap.add_argument("--upload-timeout", type=float, default=300.0, help="HTTP upload timeout in seconds")
    ap.add_argument("--wait-timeout", type=float, default=180.0, help="Post-reboot readiness timeout in seconds")
    ap.add_argument("--tail-logs", type=int, default=0, help="Fetch last N log bytes after reboot when --wait-ready is set")
    return ap.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    try:
        res = deploy(parse_args(argv))
    except Exception as exc:
        print(f"deploy failed: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(res, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
