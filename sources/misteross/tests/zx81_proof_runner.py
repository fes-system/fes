"""Phase-budgeted subprocess runner for DE25 ZX81 native proof tests."""
from __future__ import annotations

from dataclasses import dataclass
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time


@dataclass(frozen=True)
class ProofPhaseRunResult:
    returncode: int | None
    timed_out: bool
    timeout_phase: str | None
    elapsed: float
    rtl_build_s: float | None
    native_build_s: float | None
    scenarios_s: float | None
    scenario_timings: dict[str, float]
    completed_scenarios: tuple[str, ...]
    active_scenario: str | None
    pending_scenarios: tuple[str, ...]
    stdout: str
    stderr: str


def is_zombie_pid(pid: int) -> bool:
    """Return True when /proc reports pid as a terminated zombie ('Z')."""
    try:
        stat = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8", errors="replace")
    except OSError:
        return False
    after = stat.rsplit(")", 1)
    return len(after) == 2 and after[1].lstrip().startswith("Z")


def _pgid_has_live_process(pgid: int) -> bool:
    try:
        os.killpg(pgid, 0)
    except ProcessLookupError:
        return False
    proc_root = Path("/proc")
    if proc_root.is_dir():
        found_any = False
        for entry in proc_root.iterdir():
            if not entry.name.isdigit():
                continue
            try:
                stat = (entry / "stat").read_text(encoding="utf-8", errors="replace")
            except OSError:
                continue
            after = stat.rsplit(")", 1)
            if len(after) != 2:
                continue
            fields = after[1].split()
            if len(fields) >= 3 and fields[2] == str(pgid):
                found_any = True
                if fields[0] != "Z":
                    return True
        if found_any:
            return False
    return True


def _stop_and_reap_process_group(proc: subprocess.Popen, grace_seconds: float) -> None:
    """Stop and reap only the owned process group rooted at proc.pid."""
    try:
        if proc.poll() is None:
            try:
                os.kill(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                proc.wait(timeout=grace_seconds)
            except subprocess.TimeoutExpired:
                pass
        try:
            os.killpg(proc.pid, signal.SIGTERM)
        except ProcessLookupError:
            pass
        deadline = time.monotonic() + 1.0
        while time.monotonic() < deadline and _pgid_has_live_process(proc.pid):
            time.sleep(0.05)
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        for _ in range(40):
            if not _pgid_has_live_process(proc.pid):
                break
            time.sleep(0.05)
    finally:
        if proc.poll() is None:
            try:
                proc.kill()
            except ProcessLookupError:
                pass
        proc.wait()


def _read_tail(path: Path, limit: int = 2000) -> str:
    if not path.is_file():
        return ""
    return path.read_text(encoding="utf-8", errors="replace")[-limit:]


def run_proof_with_phase_budgets(
    command: list[str],
    *,
    cwd: Path,
    output_dir: Path,
    server_binary_rel: str,
    scenarios: tuple[str, ...],
    build_timeout: float,
    scenario_timeout: float,
    env: dict[str, str] | None = None,
    poll_interval: float = 0.2,
    grace_seconds: float = 5.0,
) -> ProofPhaseRunResult:
    """Enforce separate cold-build and post-build scenario execution budgets."""
    logs_dir = output_dir / "logs"
    started = time.monotonic()
    wall_started = time.time()
    rtl_build_done: float | None = None
    native_build_done: float | None = None
    server_log_seen: dict[str, float] = {}
    client_log_seen: dict[str, float] = {}

    def scan_progress(now: float) -> None:
        nonlocal rtl_build_done, native_build_done
        if rtl_build_done is None and (logs_dir / "rtl-build.log").is_file() and (output_dir / server_binary_rel).is_file():
            rtl_build_done = now
        if native_build_done is None and (logs_dir / "native-build.log").is_file() and (output_dir / "client-native").is_file():
            if rtl_build_done is None:
                rtl_build_done = now
            native_build_done = now
        if native_build_done is not None:
            for scenario in scenarios:
                if scenario not in server_log_seen and (logs_dir / f"native-{scenario}-server.log").is_file():
                    server_log_seen[scenario] = now
                if scenario not in client_log_seen and (logs_dir / f"native-{scenario}-client.log").is_file():
                    if scenario not in server_log_seen:
                        server_log_seen[scenario] = now
                    client_log_seen[scenario] = now

    def fallback_offset(path: Path, low: float, high: float) -> float:
        offset = path.stat().st_mtime - wall_started
        return max(low, min(high, offset))

    def active_scenario_status() -> tuple[str | None, str]:
        for scenario in scenarios:
            if scenario in server_log_seen and scenario not in client_log_seen:
                return scenario, "client-or-server"
        for scenario in scenarios:
            if scenario not in client_log_seen:
                return scenario, "server-startup"
        return None, "teardown"

    timed_out = False
    timeout_phase: str | None = None
    with tempfile.TemporaryDirectory(prefix="fes-proof-runner-") as scratch:
        out_path = Path(scratch) / "stdout.log"
        err_path = Path(scratch) / "stderr.log"
        with out_path.open("w+", encoding="utf-8", errors="replace") as out_f, \
                err_path.open("w+", encoding="utf-8", errors="replace") as err_f:
            proc = subprocess.Popen(
                command,
                cwd=cwd,
                env=env,
                stdout=out_f,
                stderr=err_f,
                start_new_session=True,
            )
            try:
                while proc.poll() is None:
                    now = time.monotonic() - started
                    scan_progress(now)
                    if native_build_done is None:
                        if now > build_timeout:
                            timed_out = True
                            timeout_phase = "native-build" if rtl_build_done is not None else "rtl-build"
                            _stop_and_reap_process_group(proc, grace_seconds=grace_seconds)
                            break
                    elif now - native_build_done > scenario_timeout:
                        timed_out = True
                        active, stage = active_scenario_status()
                        timeout_phase = f"scenario:{active or 'none'}:{stage}"
                        _stop_and_reap_process_group(proc, grace_seconds=grace_seconds)
                        break
                    time.sleep(poll_interval)
            except BaseException:
                _stop_and_reap_process_group(proc, grace_seconds=grace_seconds)
                raise
        finished = time.monotonic() - started
        stdout = out_path.read_text(encoding="utf-8", errors="replace")
        stderr = err_path.read_text(encoding="utf-8", errors="replace")

    # Fill in timestamps if an ultra-fast build or scenario finished between polls.
    rtl_log = logs_dir / "rtl-build.log"
    native_log = logs_dir / "native-build.log"
    if rtl_build_done is None and rtl_log.is_file() and (output_dir / server_binary_rel).is_file():
        rtl_build_done = fallback_offset(rtl_log, 0.0, finished)
    if native_build_done is None and native_log.is_file() and (output_dir / "client-native").is_file():
        low = rtl_build_done if rtl_build_done is not None else 0.0
        if rtl_build_done is None:
            rtl_build_done = low
        native_build_done = fallback_offset(native_log, low, finished)
    if native_build_done is not None:
        prev = native_build_done
        for scenario in scenarios:
            srv_log = logs_dir / f"native-{scenario}-server.log"
            cli_log = logs_dir / f"native-{scenario}-client.log"
            if scenario not in server_log_seen and srv_log.is_file():
                server_log_seen[scenario] = fallback_offset(srv_log, prev, finished)
            if scenario not in client_log_seen and cli_log.is_file():
                s_start = server_log_seen.get(scenario, prev)
                if scenario not in server_log_seen:
                    server_log_seen[scenario] = s_start
                client_log_seen[scenario] = fallback_offset(cli_log, s_start, finished)
            if scenario in client_log_seen:
                prev = max(prev, client_log_seen[scenario])

    rtl_build_s = rtl_build_done
    native_build_s = (native_build_done - rtl_build_done) if (native_build_done is not None and rtl_build_done is not None) else None
    scenarios_s = (finished - native_build_done) if native_build_done is not None else None
    scenario_timings: dict[str, float] = {}
    for scenario in scenarios:
        if scenario in client_log_seen:
            scenario_timings[scenario] = client_log_seen[scenario] - server_log_seen.get(scenario, native_build_done or 0.0)
        elif scenario in server_log_seen:
            scenario_timings[scenario] = finished - server_log_seen[scenario]

    completed = tuple(s for s in scenarios if s in client_log_seen)
    active, _ = active_scenario_status() if native_build_done is not None else (None, "build")
    if not timed_out and proc.returncode == 0:
        active = None
    pending = tuple(s for s in scenarios if s not in client_log_seen and s != active)

    return ProofPhaseRunResult(
        returncode=None if timed_out else proc.returncode,
        timed_out=timed_out,
        timeout_phase=timeout_phase,
        elapsed=finished,
        rtl_build_s=rtl_build_s,
        native_build_s=native_build_s,
        scenarios_s=scenarios_s,
        scenario_timings=scenario_timings,
        completed_scenarios=completed,
        active_scenario=active,
        pending_scenarios=pending,
        stdout=stdout,
        stderr=stderr,
    )


def format_diagnostics(result: ProofPhaseRunResult, output_dir: Path) -> str:
    """Format build/startup/scenario phase timings and log tails for failure triage."""
    status = f"timed out in phase {result.timeout_phase}" if result.timed_out else f"exited rc={result.returncode}"
    lines = [
        f"proof {status} after {result.elapsed:.2f}s",
        f"phases: rtl_build={f'{result.rtl_build_s:.2f}s' if result.rtl_build_s is not None else 'incomplete'} "
        f"native_build={f'{result.native_build_s:.2f}s' if result.native_build_s is not None else 'incomplete'} "
        f"scenarios={f'{result.scenarios_s:.2f}s' if result.scenarios_s is not None else 'not-started'}",
        f"completed_scenarios={list(result.completed_scenarios)} active_scenario={result.active_scenario} pending_scenarios={list(result.pending_scenarios)}",
    ]
    if result.scenario_timings:
        formatted = ", ".join(f"{name}={dur:.2f}s" for name, dur in result.scenario_timings.items())
        lines.append(f"scenario_timings: {formatted}")

    logs_dir = output_dir / "logs"
    tail_candidates: list[tuple[str, Path]] = [
        ("rtl-build.log", logs_dir / "rtl-build.log"),
        ("native-build.log", logs_dir / "native-build.log"),
    ]
    if result.active_scenario:
        tail_candidates.extend([
            (f"native-{result.active_scenario}-server.log", logs_dir / f"native-{result.active_scenario}-server.log"),
            (f"native-{result.active_scenario}-client.log", logs_dir / f"native-{result.active_scenario}-client.log"),
        ])
    for label, path in tail_candidates:
        tail = _read_tail(path)
        if tail:
            lines.append(f"--- {label} tail ---\n{tail}")
    if result.stdout:
        lines.append(f"--- stdout tail ---\n{result.stdout[-2000:]}")
    if result.stderr:
        lines.append(f"--- stderr tail ---\n{result.stderr[-2000:]}")
    return "\n".join(lines)
