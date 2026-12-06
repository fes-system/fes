#!/usr/bin/env python3
"""Wake an on-demand Google Compute Engine burst host without the gcloud SDK.

Reads local machine configuration from (first present):
  1. $FES_GCP_BURST_CONFIG
  2. ~/.config/fes/gcp-burst.toml
  3. /etc/fes/gcp-burst.toml

Example configuration (kept private outside Git):

    project = "fes-burst-123456"
    zone = "europe-west3-a"
    instance = "fes-gcp-burst"
    key_file = "/home/user/.config/fes/gcp-burst-waker.json"

The service account needs only `compute.instances.get` and
`compute.instances.start` bound to that single VM instance. Shutdown is owned
by the VM's own idle timer (`fes-idle-poweroff.timer`).
"""
from __future__ import annotations

import argparse
import base64
from dataclasses import dataclass
import json
import math
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import tomllib
import urllib.error
import urllib.parse
import urllib.request

COMPUTE_SCOPE = "https://www.googleapis.com/auth/compute"
DEFAULT_TOKEN_URI = "https://oauth2.googleapis.com/token"
COMPUTE_API_ROOT = "https://compute.googleapis.com/compute/v1"
DEFAULT_WAKE_TIMEOUT_SECONDS = 180.0
DEFAULT_CONFIG_ENV = "FES_GCP_BURST_CONFIG"
DEFAULT_SSH = ("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=15")
WAKING_STAMP = "/tmp/fes-burst-waking"
SAFE_NAME_CHARS = set("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.")


class BurstError(RuntimeError):
    """Raised when burst configuration is invalid or waking the VM fails."""


@dataclass(frozen=True)
class BurstConfig:
    project: str
    zone: str
    instance: str
    key_file: Path
    ssh_host: str
    wake_timeout_seconds: float = DEFAULT_WAKE_TIMEOUT_SECONDS
    source: Path | None = None


def _validate_identifier(label: str, value: object) -> str:
    if not isinstance(value, str) or not value.strip() or any(c not in SAFE_NAME_CHARS for c in value):
        raise BurstError(f"gcp-burst config {label!r} must be a non-empty identifier without spaces")
    return value


def config_candidates(explicit: str | Path | None = None) -> list[Path]:
    if explicit is not None:
        return [Path(explicit).expanduser()]
    env_path = os.environ.get(DEFAULT_CONFIG_ENV, "").strip()
    if env_path:
        return [Path(env_path).expanduser()]
    return [Path.home() / ".config" / "fes" / "gcp-burst.toml", Path("/etc/fes/gcp-burst.toml")]


def load_config(path: str | Path | None = None) -> BurstConfig | None:
    """Load local GCP burst configuration, or None when unconfigured."""
    chosen: Path | None = None
    for candidate in config_candidates(path):
        if candidate.exists():
            chosen = candidate
            break
    if chosen is None:
        if path is not None or os.environ.get(DEFAULT_CONFIG_ENV, "").strip():
            raise BurstError(f"GCP burst config file not found: {config_candidates(path)[0]}")
        return None
    if not chosen.is_file():
        raise BurstError(f"GCP burst config is not a regular file: {chosen}")
    try:
        data = tomllib.loads(chosen.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise BurstError(f"cannot read GCP burst config {chosen}: {error}") from error
    project = _validate_identifier("project", data.get("project"))
    zone = _validate_identifier("zone", data.get("zone"))
    instance = _validate_identifier("instance", data.get("instance"))
    ssh_host = _validate_identifier("ssh_host", data.get("ssh_host", instance))
    raw_key = data.get("key_file")
    if not isinstance(raw_key, str) or not raw_key.strip():
        raise BurstError(f"gcp-burst config {chosen} must set 'key_file'")
    key_file = Path(raw_key).expanduser()
    if not key_file.is_absolute():
        key_file = (chosen.parent / key_file).resolve()
    raw_timeout = data.get("wake_timeout_seconds", DEFAULT_WAKE_TIMEOUT_SECONDS)
    if (isinstance(raw_timeout, bool)
            or not isinstance(raw_timeout, (int, float))
            or not math.isfinite(raw_timeout)
            or raw_timeout <= 0):
        raise BurstError(f"gcp-burst config {chosen} 'wake_timeout_seconds' must be a finite positive number")
    return BurstConfig(
        project=project,
        zone=zone,
        instance=instance,
        key_file=key_file,
        ssh_host=ssh_host,
        wake_timeout_seconds=float(raw_timeout),
        source=chosen,
    )


def configured_for_host(host: str, path: str | Path | None = None) -> BurstConfig | None:
    """Return BurstConfig when host is configured as the local GCP burst target."""
    try:
        config = load_config(path)
    except BurstError:
        return None
    if config is not None and config.ssh_host == host:
        return config
    return None


def _b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


def _sign_rs256(message: bytes, private_key_pem: str) -> bytes:
    """Sign message with RS256 using the system openssl binary."""
    with tempfile.TemporaryDirectory(prefix="fes-gcp-key-") as tmp:
        key_path = Path(tmp) / "sa.pem"
        fd = os.open(key_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            os.write(fd, private_key_pem.encode("utf-8"))
        finally:
            os.close(fd)
        try:
            result = subprocess.run(
                ["openssl", "dgst", "-sha256", "-sign", str(key_path)],
                input=message,
                capture_output=True,
                check=False,
            )
        except FileNotFoundError as error:
            raise BurstError("openssl is required to sign GCP service-account tokens") from error
    if result.returncode != 0:
        detail = result.stderr.decode(errors="replace").strip()
        raise BurstError(f"openssl failed to sign service-account JWT: {detail}")
    return result.stdout


def load_service_account(key_file: Path) -> dict:
    if not key_file.is_file():
        raise BurstError(f"GCP service-account key not found: {key_file}")
    try:
        data = json.loads(key_file.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as error:
        raise BurstError(f"cannot read GCP service-account key {key_file}: {error}") from error
    for field in ("client_email", "private_key"):
        if not isinstance(data.get(field), str) or not data[field].strip():
            raise BurstError(f"GCP service-account key {key_file} is missing {field!r}")
    return data


def build_jwt(account: dict, now: int | None = None) -> str:
    issued = int(time.time()) if now is None else int(now)
    header = {"alg": "RS256", "typ": "JWT"}
    if isinstance(account.get("private_key_id"), str) and account["private_key_id"]:
        header["kid"] = account["private_key_id"]
    claims = {
        "iss": account["client_email"],
        "scope": COMPUTE_SCOPE,
        "aud": account.get("token_uri") or DEFAULT_TOKEN_URI,
        "iat": issued,
        "exp": issued + 300,
    }
    signing_input = (
        _b64url(json.dumps(header, separators=(",", ":")).encode("utf-8"))
        + "."
        + _b64url(json.dumps(claims, separators=(",", ":")).encode("utf-8"))
    )
    signature = _sign_rs256(signing_input.encode("ascii"), account["private_key"])
    return signing_input + "." + _b64url(signature)


def _http_json(url: str, *, method: str = "GET", headers: dict[str, str] | None = None,
               body: bytes | None = None, timeout: float = 20) -> dict:
    request = urllib.request.Request(url, data=body, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            payload = response.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as error:
        detail = error.read().decode("utf-8", errors="replace").strip()[:300]
        raise BurstError(f"GCP API {method} {url} failed (HTTP {error.code}): {detail}") from error
    except (urllib.error.URLError, TimeoutError, OSError) as error:
        raise BurstError(f"GCP API {method} {url} failed: {error}") from error
    if not payload.strip():
        return {}
    try:
        return json.loads(payload)
    except json.JSONDecodeError as error:
        raise BurstError(f"GCP API returned non-JSON response: {payload[:200]}") from error


def fetch_access_token(config: BurstConfig, timeout: float = 20) -> str:
    account = load_service_account(config.key_file)
    token_uri = account.get("token_uri") or DEFAULT_TOKEN_URI
    assertion = build_jwt(account)
    form = urllib.parse.urlencode({
        "grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
        "assertion": assertion,
    }).encode("ascii")
    response = _http_json(
        token_uri,
        method="POST",
        headers={"Content-Type": "application/x-www-form-urlencoded"},
        body=form,
        timeout=timeout,
    )
    token = response.get("access_token")
    if not isinstance(token, str) or not token:
        raise BurstError("GCP token endpoint returned no access_token")
    return token


def _instance_url(config: BurstConfig, suffix: str = "") -> str:
    base = (f"{COMPUTE_API_ROOT}/projects/{urllib.parse.quote(config.project, safe='')}"
            f"/zones/{urllib.parse.quote(config.zone, safe='')}"
            f"/instances/{urllib.parse.quote(config.instance, safe='')}")
    return base + suffix


def instance_status(config: BurstConfig, *, token: str | None = None, timeout: float = 20) -> str:
    access_token = token or fetch_access_token(config, timeout=timeout)
    data = _http_json(
        _instance_url(config),
        method="GET",
        headers={"Authorization": f"Bearer {access_token}"},
        timeout=timeout,
    )
    status = data.get("status")
    if not isinstance(status, str) or not status:
        raise BurstError(f"GCP instance {config.instance} response lacked 'status'")
    return status


def start_instance(config: BurstConfig, *, token: str | None = None, timeout: float = 20) -> dict:
    access_token = token or fetch_access_token(config, timeout=timeout)
    return _http_json(
        _instance_url(config, "/start"),
        method="POST",
        headers={"Authorization": f"Bearer {access_token}", "Content-Length": "0"},
        body=b"",
        timeout=timeout,
    )


def mark_waking_over_ssh(host: str, *, ssh_cmd: tuple[str, ...] = DEFAULT_SSH, timeout: float = 10) -> bool:
    """Confirm SSH is accepting commands and touch WAKING_STAMP so the idle
    timer does not power the VM off before the incoming job claims a slot."""
    try:
        result = subprocess.run(
            [*ssh_cmd, host, "touch", WAKING_STAMP],
            capture_output=True,
            text=True,
            timeout=max(timeout, 1),
            check=False,
        )
        return result.returncode == 0
    except (subprocess.TimeoutExpired, OSError):
        return False


def ensure_awake(config: BurstConfig, *, deadline: float | None = None,
                 wait_ssh: bool = True, poll_seconds: float = 3.0,
                 ssh_cmd: tuple[str, ...] = DEFAULT_SSH) -> dict:
    """Start the burst VM if stopped and wait until GCE reports RUNNING and
    (when wait_ssh is True) SSH responds."""
    if not math.isfinite(config.wake_timeout_seconds) or config.wake_timeout_seconds <= 0:
        raise BurstError("wake_timeout_seconds must be a finite positive number")
    if deadline is not None and not math.isfinite(deadline):
        raise BurstError("deadline must be a finite number")
    if not math.isfinite(poll_seconds) or poll_seconds <= 0:
        raise BurstError("poll_seconds must be a finite positive number")
    started_at = time.monotonic()
    limit = started_at + config.wake_timeout_seconds
    if deadline is not None:
        limit = min(limit, deadline)
    token = fetch_access_token(config, timeout=min(20.0, max(limit - time.monotonic(), 5.0)))
    triggered_start = False
    last_status = ""

    while True:
        left = limit - time.monotonic()
        if left <= 0:
            raise BurstError(f"timed out waking {config.instance} (last GCE status: {last_status or 'unknown'})")
        last_status = instance_status(config, token=token, timeout=min(20.0, max(left, 5.0)))
        if last_status == "RUNNING":
            break
        if last_status in ("TERMINATED", "STOPPED", "SUSPENDED"):
            print(f"gcp_burst: starting {config.instance} ({config.zone}, currently {last_status})",
                  file=sys.stderr, flush=True)
            start_instance(config, token=token, timeout=min(20.0, max(left, 5.0)))
            triggered_start = True
        elif last_status not in ("PROVISIONING", "STAGING", "STOPPING", "SUSPENDING", "REPAIRING"):
            raise BurstError(f"unexpected GCE status {last_status!r} for {config.instance}")
        time.sleep(min(poll_seconds, max(0.0, limit - time.monotonic())))

    if wait_ssh:
        while True:
            left = limit - time.monotonic()
            if left <= 0:
                raise BurstError(f"{config.instance} is RUNNING in GCE but SSH did not become ready in time")
            if mark_waking_over_ssh(config.ssh_host, ssh_cmd=ssh_cmd, timeout=min(10.0, left)):
                break
            time.sleep(min(poll_seconds, max(0.0, limit - time.monotonic())))

    return {
        "instance": config.instance,
        "zone": config.zone,
        "ssh_host": config.ssh_host,
        "status": last_status,
        "started": triggered_start,
        "elapsed_seconds": round(time.monotonic() - started_at, 2),
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--config", default=None, help="path to gcp-burst.toml")
    sub = parser.add_subparsers(dest="action", required=True)
    sub.add_parser("status", help="print the configured burst VM's GCE status")
    wake_parser = sub.add_parser("wake", help="start the burst VM if stopped and wait for SSH")
    wake_parser.add_argument("--no-ssh", action="store_true", help="return once GCE reports RUNNING")
    args = parser.parse_args(argv)
    try:
        config = load_config(args.config)
        if config is None:
            print("gcp_burst: not configured (no ~/.config/fes/gcp-burst.toml or /etc/fes/gcp-burst.toml)",
                  file=sys.stderr)
            return 2
        if args.action == "status":
            state = instance_status(config)
            print(json.dumps({"instance": config.instance, "zone": config.zone,
                              "ssh_host": config.ssh_host, "status": state}, indent=2))
            return 0
        outcome = ensure_awake(config, wait_ssh=not args.no_ssh)
        print(json.dumps(outcome, indent=2))
        return 0
    except BurstError as error:
        print(f"gcp_burst: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
